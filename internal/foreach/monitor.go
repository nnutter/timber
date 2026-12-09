package foreach

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/process"
	"github.com/nnutter/timber/internal/terminal"
	"github.com/nnutter/timber/internal/timber"
)

const (
	pollInterval      = time.Second
	queuePollInterval = 250 * time.Millisecond
)

type waveDispatch func(context.Context, batchRun, []timber.WorktreeRef, Task) (batchRun, error)

// Run dispatches jobs to a dedicated batch session. An interactive caller can
// submit more jobs from the dashboard until they leave it.
func Run(ctx context.Context, command Command, root, name, orchestrator string, members []timber.WorktreeRef, task Task, limit int, input io.Reader, output io.Writer) error {
	if limit < 0 {
		return errors.New("concurrency limit must not be negative")
	}
	backend, err := newBatchBackend(ctx, command, orchestrator)
	if err != nil {
		return err
	}
	run, err := initialRun(ctx, backend, root, name, members, task, limit, input)
	if err != nil {
		return err
	}
	defer func() { cleanResults(run.results) }()
	if sig, ok := process.InterruptSignal(ctx); ok {
		return run.forwardInterrupt(ctx, run.jobs, sig)
	}
	dispatch := func(ctx context.Context, current batchRun, targets []timber.WorktreeRef, next Task) (batchRun, error) {
		current.jobs = nil
		current.queue = nil
		return startBatch(ctx, current, root, name, targets, next)
	}
	run, detached, watchErr := watch(ctx, run, batchLabel(name), members, task.Agent, limit, dispatch, input, output)
	if sig, ok := process.InterruptSignal(ctx); ok {
		return run.forwardInterrupt(ctx, run.jobs, sig)
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if watchErr != nil {
		return fmt.Errorf("monitor %s: %w", backend.location(), watchErr)
	}
	if detached {
		_, err := fmt.Fprintln(output, "Detached from "+backend.location())
		return err
	}
	if len(run.jobs) == 0 {
		return nil
	}
	_, err = fmt.Fprintln(output, renderJobs(run.jobs))
	return errors.Join(jobFailures(run.jobs), err)
}

func newBatchBackend(ctx context.Context, command Command, orchestrator string) (batchRun, error) {
	backend := batchRun{command: command}
	if orchestrator != "herdr" {
		return backend, nil
	}
	client, err := newHerdrClient(ctx, command)
	if err != nil {
		return batchRun{}, err
	}
	backend.herdr = client
	return backend, nil
}

func initialRun(ctx context.Context, run batchRun, root, name string, members []timber.WorktreeRef, task Task, limit int, input io.Reader) (batchRun, error) {
	if !task.empty() {
		ready, queued := splitWave(members, task, nil, limit)
		started, err := startBatch(ctx, run, root, name, ready, task)
		started.queue = queued
		return started, err
	}
	if !terminal.IsInteractive(input) {
		return batchRun{}, errors.New("foreach dashboard requires a terminal; pass a command or an agent prompt for redirected input")
	}
	return run, nil
}

func watch(ctx context.Context, run batchRun, label string, members []timber.WorktreeRef, agent string, limit int, dispatch waveDispatch, input io.Reader, output io.Writer) (batchRun, bool, error) {
	if !terminal.IsInteractive(input) {
		run = watchText(ctx, run, label, dispatch, limit)
		return run, false, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var watcher *rexWatcher
	if !run.herdr.active() {
		watcher = startRexWatcher(ctx, run, label)
	}
	editor := textarea.New()
	editor.SetHeight(3)
	editor.CharLimit = 0
	editor.ShowLineNumbers = false
	editor.Prompt = "> "
	editor.Placeholder = "Prompt or !command"
	if agent != "" {
		editor.Placeholder = "Prompt for " + agent + " or !command"
	}
	screen := new(monitor{
		run:       run,
		label:     label,
		members:   members,
		selection: worktreeSelection{disabled: make(map[string]bool)},
		ctx:       ctx,
		watcher:   watcher,
		agent:     agent,
		limit:     limit,
		queue:     run.queue,
		dispatch:  dispatch,
		editor:    editor,
		height:    24,
		table:     viewport.New(viewport.WithWidth(80), viewport.WithHeight(20)),
	})
	screen.run.queue = nil
	screen.run.jobs = dashboardJobs(run.jobs, nil)
	for _, member := range members {
		screen.rows = append(screen.rows, worktreeStatus{repo: member.Repo, agent: paneStatus{state: "idle"}, command: paneStatus{state: "idle"}})
	}
	_, err := tea.NewProgram(screen, tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(input), tea.WithOutput(output)).Run()
	cancel()
	if watcher != nil {
		watcher.wait()
	}
	if screen.inflight != nil {
		<-screen.inflight.done
		screen.accept(screen.inflight.message)
	}
	if screen.draining != nil {
		<-screen.draining.done
		screen.acceptQueued(screen.draining.message)
	}
	for _, previous := range screen.previous {
		cleanResults(previous)
	}
	return screen.run, screen.detached, err
}

func watchText(ctx context.Context, run batchRun, label string, dispatch waveDispatch, limit int) batchRun {
	if !run.herdr.active() {
		return watchTextRex(ctx, run, label, dispatch, limit)
	}
	for watchPending(run) {
		run.jobs = run.refresh(ctx, run.jobs)
		run = drainTextQueue(ctx, run, dispatch, limit)
		if !watchPending(run) {
			break
		}
		interval := pollInterval
		if len(run.queue) > 0 {
			interval = queuePollInterval
		}
		select {
		case <-ctx.Done():
			return run
		case <-time.After(interval):
		}
	}
	return run
}

func watchTextRex(ctx context.Context, run batchRun, label string, dispatch waveDispatch, limit int) batchRun {
	if !watchPending(run) {
		return run
	}
	watchCtx, cancel := context.WithCancel(ctx)
	watcher := startRexWatcher(watchCtx, run, label)
	defer func() {
		cancel()
		watcher.wait()
	}()
	var minSeq uint64
	for watchPending(run) {
		select {
		case <-ctx.Done():
			return run
		case <-watcher.updates():
		}
		update := watcher.current()
		if update.snapshot == nil {
			continue
		}
		if update.syncSeq < minSeq {
			continue
		}
		run.jobs = refreshJobs(ctx, update.snapshot, run.jobs)
		before := len(run.jobs)
		run = drainTextQueue(ctx, run, dispatch, limit)
		if !watchPending(run) {
			break
		}
		if len(run.jobs) > before {
			minSeq = watcher.syncSession(run.session)
		}
	}
	return run
}

func watchPending(run batchRun) bool {
	if pending(run.jobs) {
		return true
	}
	return len(run.queue) > 0
}

func drainTextQueue(ctx context.Context, run batchRun, dispatch waveDispatch, limit int) batchRun {
	for len(run.queue) > 0 {
		if ctx.Err() != nil {
			return run
		}
		members, next, remaining := popQueuedWave(run.queue, run.jobs, limit)
		if len(members) == 0 {
			return run
		}
		wave, err := dispatch(ctx, run, members, next)
		run.queue = remaining
		if err != nil {
			run.jobs = append(run.jobs, failedWaveJobs(members, next, err)...)
			continue
		}
		run.session, run.results = wave.session, wave.results
		run.jobs = append(run.jobs, wave.jobs...)
	}
	return run
}

type monitor struct {
	run       batchRun
	label     string
	members   []timber.WorktreeRef
	selection worktreeSelection
	rows      []worktreeStatus
	ctx       context.Context
	watcher   *rexWatcher
	minSeq    uint64
	agent     string
	limit     int
	queue     []queuedItem
	starting  []queuedItem
	dispatch  waveDispatch
	editor    textarea.Model
	mode      promptMode
	table     viewport.Model
	height    int
	notice    string
	round     int
	inflight  *submission
	draining  *submission
	detached  bool
	previous  []string
	picker    *agentPicker
}

func (m *monitor) Init() tea.Cmd {
	if m.watcher != nil {
		return tea.Batch(m.editor.Focus(), m.awaitWatcher())
	}
	return tea.Batch(m.editor.Focus(), m.refresh())
}

func (m *monitor) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyPressMsg:
		return m, m.key(message)
	case tea.WindowSizeMsg:
		m.resize(message)
	case jobsMessage:
		return m, m.updateJobs(message)
	case rexUpdateMessage:
		return m, m.applyRexUpdate(message.update)
	case refreshMessage:
		if message.round == m.round {
			return m, m.refresh()
		}
	case dispatchMessage:
		return m, m.handleDispatch(message)
	case signalMessage:
		if message.err != nil {
			m.notice = message.err.Error()
		}
		return m, nil
	}
	return m, m.updateInput(message)
}

func (m *monitor) View() tea.View {
	if m.picker != nil {
		view := tea.NewView(m.picker.view(m.height))
		view.AltScreen = true
		return view
	}
	m.table.SetContent(renderWorktrees(m.rows, m.run.jobs, m.queue, m.starting, m.selection, !m.editor.Focused()))
	footer := "↑/↓ move   space toggle   a enable all   x disable all   tab edit   q detach"
	if m.editor.Focused() {
		footer = "INSERT   esc normal   enter submit   alt+enter newline   tab worktrees"
		if m.mode.normal {
			footer = "NORMAL   i insert   enter submit   tab worktrees   q detach"
		}
	}
	if m.notice != "" {
		footer += "\n" + display.WarningStyle.Render(ansi.Strip(m.notice))
	}
	title := strings.TrimSuffix(m.label, batchLabelSuffix)
	view := tea.NewView(title + "\n\n" + m.table.View() + "\n" + m.editor.View() + "\n" + footer)
	view.AltScreen = true
	return view
}

func (m *monitor) accept(message dispatchMessage) {
	m.inflight = nil
	m.notice = ""
	if message.err != nil {
		m.notice = message.err.Error()
		return
	}
	m.mergeRun(message.run)
	m.queue = append(m.queue, message.queued...)
	m.editor.Reset()
	m.mode.goTop = false
}

func (m *monitor) acceptQueued(message dispatchMessage) {
	m.draining = nil
	m.starting = nil
	if message.err != nil {
		m.notice = message.err.Error()
		return
	}
	m.mergeRun(message.run)
}

func (m *monitor) applyRexRows(update rexWatchUpdate) {
	rows, err := observeWorktrees(m.ctx, update.snapshot, m.members, update.legacy)
	if err != nil {
		return
	}
	m.rows = rows
	if update.syncSeq >= m.minSeq {
		m.run.session = update.session
	}
	if m.agent == "" {
		if name := attachedAgent(m.rows); name != "" {
			m.setAgent(name)
		}
	}
}

func (m *monitor) applyRexUpdate(update rexWatchUpdate) tea.Cmd {
	next := m.awaitWatcher()
	if update.err != nil {
		m.notice = update.err.Error()
		return next
	}
	if update.snapshot == nil {
		return next
	}
	m.applyRexRows(update)
	if update.syncSeq < m.minSeq || m.submitting() {
		return next
	}
	m.run.jobs = refreshJobs(m.ctx, update.snapshot, m.run.jobs)
	m.cleanFinishedResults()
	if drain := m.drainQueue(); drain != nil {
		return tea.Batch(next, drain)
	}
	return next
}

func (m *monitor) awaitWatcher() tea.Cmd {
	if m.watcher == nil {
		return nil
	}
	ctx, watcher := m.ctx, m.watcher
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-watcher.updates():
			return rexUpdateMessage{update: watcher.current()}
		}
	}
}

func (m *monitor) cleanFinishedResults() {
	active := make(map[string]bool)
	for _, item := range m.run.jobs {
		if !item.done || item.liveWorker() {
			active[filepath.Dir(item.result)] = true
		}
	}
	m.previous = slices.DeleteFunc(m.previous, func(directory string) bool {
		if active[directory] {
			return false
		}
		cleanResults(directory)
		return true
	})
}

func (m *monitor) detach() tea.Cmd {
	m.detached = m.hasPendingWork()
	return tea.Quit
}

func (m *monitor) drainQueue() tea.Cmd {
	if m.draining != nil || m.submitting() {
		return nil
	}
	if len(m.queue) == 0 {
		return nil
	}
	members, next, remaining := popQueuedWave(m.queue, m.effectiveJobs(), m.limit)
	if len(members) == 0 {
		return nil
	}
	m.queue = remaining
	m.starting = make([]queuedItem, 0, len(members))
	for _, member := range members {
		m.starting = append(m.starting, queuedItem{member: member, task: next})
	}
	request := new(submission{done: make(chan struct{})})
	m.draining = request
	ctx, current, dispatch := m.ctx, m.run, m.dispatch
	go func() {
		run, err := dispatch(ctx, current, members, next)
		request.message = dispatchMessage{run: run, fromQueue: true, err: err}
		close(request.done)
	}()
	return func() tea.Msg {
		<-request.done
		return request.message
	}
}

func (m *monitor) effectiveJobs() []job {
	if len(m.starting) == 0 {
		return m.run.jobs
	}
	effective := make([]job, len(m.run.jobs), len(m.run.jobs)+len(m.starting))
	copy(effective, m.run.jobs)
	for _, item := range m.starting {
		effective = append(effective, job{repo: item.member.Repo, agent: item.isAgent()})
	}
	return effective
}

func (m *monitor) handleDispatch(message dispatchMessage) tea.Cmd {
	if message.fromQueue {
		m.acceptQueued(message)
	} else {
		m.accept(message)
	}
	if m.watcher != nil {
		m.minSeq = m.watcher.syncSession(m.run.session)
		return nil
	}
	m.round++
	return m.refresh()
}

func (m *monitor) hasPendingWork() bool {
	if pending(m.run.jobs) {
		return true
	}
	if m.hasQueuedWork() {
		return true
	}
	return m.submitting()
}

func (m *monitor) hasQueuedWork() bool {
	if len(m.queue) > 0 {
		return true
	}
	return m.draining != nil
}

func (m *monitor) key(key tea.KeyPressMsg) tea.Cmd {
	if m.picker != nil {
		return m.keyPicker(key)
	}
	switch key.String() {
	case "tab":
		m.mode.goTop = false
		if m.editor.Focused() {
			m.editor.Blur()
			return nil
		}
		return m.editor.Focus()
	case "ctrl+c":
		return m.send(syscall.SIGINT)
	}
	if m.editor.Focused() {
		return m.keyInput(key)
	}
	return m.keySelection(key)
}

func (m *monitor) keyInput(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		return m.mode.escape(&m.editor)
	case "alt+enter":
		if m.mode.normal {
			return nil
		}
		if !m.submitting() {
			m.editor.InsertString("\n")
		}
		return nil
	case "enter":
		return m.submit()
	}
	if m.mode.normal {
		return m.keyNormal(key)
	}
	return m.updateInput(key)
}

func (m *monitor) keyNormal(key tea.KeyPressMsg) tea.Cmd {
	if key.String() == "q" {
		return m.detach()
	}
	if m.submitting() {
		return nil
	}
	return m.mode.edit(&m.editor, key.String())
}

func (m *monitor) keyPicker(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		m.picker = nil
	case "up", "ctrl+p":
		m.picker.move(-1)
	case "down", "ctrl+n":
		m.picker.move(1)
	case "enter":
		if name := m.picker.selected(); name != "" {
			m.picker = nil
			m.setAgent(name)
			return m.submit()
		}
	default:
		return m.picker.update(key)
	}
	return nil
}

func (m *monitor) keySelection(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "q", "esc":
		return m.detach()
	case "enter":
		return m.editor.Focus()
	case "t":
		return m.send(syscall.SIGTERM)
	case "up", "k":
		m.moveSelection(-1)
	case "down", "j":
		m.moveSelection(1)
	case "space":
		m.selection.toggle(m.members[m.selection.cursor].Repo)
	case "a":
		m.selection.setAll(m.members, true)
	case "x":
		m.selection.setAll(m.members, false)
	}
	return nil
}

func (m *monitor) laneBusyNotice(task Task, targets []timber.WorktreeRef) string {
	if task.Agent == "" {
		if commandsPending(m.run.jobs, targets) || queuedTargets(m.queue, targets, false) || queuedTargets(m.starting, targets, false) {
			return "Wait for the current commands to finish"
		}
		return ""
	}
	if queuedTargets(m.queue, targets, true) || queuedTargets(m.starting, targets, true) {
		return "Wait for the current agent prompts to finish"
	}
	return ""
}

func (m *monitor) mergeRun(next batchRun) {
	next.jobs = mergeDashboardJobs(next.jobs, m.run.jobs)
	if m.run.results != "" {
		if m.run.results != next.results {
			m.previous = append(m.previous, m.run.results)
		}
	}
	m.run = next
	m.cleanFinishedResults()
}

func (m *monitor) moveSelection(delta int) {
	m.selection.cursor = min(len(m.members)-1, max(0, m.selection.cursor+delta))
	line := 3 + m.selection.cursor*2
	if line < m.table.YOffset() {
		m.table.SetYOffset(line)
	} else if line >= m.table.YOffset()+m.table.Height() {
		m.table.SetYOffset(line - m.table.Height() + 1)
	}
}

func (m *monitor) refresh() tea.Cmd {
	run, round, ctx, members, label := m.run, m.round, m.ctx, m.members, m.label
	return func() tea.Msg {
		observer, err := run.observer(ctx)
		if err != nil {
			return jobsMessage{round: round, jobs: run.jobs, err: err}
		}
		jobs := refreshJobs(ctx, observer, run.jobs)
		rows, session, err := readDashboard(ctx, run, observer, label, members)
		return jobsMessage{round: round, jobs: jobs, rows: rows, session: session, err: err}
	}
}

func (m *monitor) resize(size tea.WindowSizeMsg) {
	m.height = size.Height
	if m.picker != nil {
		m.picker.query.SetWidth(max(1, size.Width-2))
	}
	m.table.SetWidth(size.Width)
	m.table.SetHeight(max(1, size.Height-9))
	m.editor.SetWidth(size.Width)
}

func (m *monitor) send(sig syscall.Signal) tea.Cmd {
	if isInterrupt(sig) {
		m.queue = nil
	}
	run, ctx := m.run, m.ctx
	return func() tea.Msg {
		return signalMessage{err: run.signal(ctx, run.jobs, sig)}
	}
}

func (m *monitor) setAgent(agent string) {
	m.agent = agent
	m.editor.Placeholder = "Prompt for " + agent + " or !command"
}

func (m *monitor) submit() tea.Cmd {
	if m.submitting() {
		return nil
	}
	text := m.editor.Value()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	task, err := inputTask(text, m.agent)
	if err != nil {
		m.notice = err.Error()
		return nil
	}
	targets := m.selection.targets(m.members)
	if len(targets) == 0 {
		m.notice = "Enable at least one worktree"
		return nil
	}
	if task.empty() {
		m.picker = newAgentPicker(m.table.Width())
		return m.picker.query.Focus()
	}
	return m.submitTask(task, targets)
}

func (m *monitor) submitTask(task Task, targets []timber.WorktreeRef) tea.Cmd {
	if message := m.laneBusyNotice(task, targets); message != "" {
		m.notice = message
		return nil
	}
	ready, queued := splitWave(targets, task, m.effectiveJobs(), m.limit)
	if len(ready) == 0 {
		m.queue = append(m.queue, queued...)
		m.notice = ""
		m.editor.Reset()
		m.mode.goTop = false
		return nil
	}
	m.round++
	m.notice = "Submitting to Rex…"
	if m.run.herdr.active() {
		m.notice = "Submitting to Herdr…"
	}
	request := new(submission{done: make(chan struct{})})
	m.inflight = request
	ctx, current, dispatch := m.ctx, m.run, m.dispatch
	go func() {
		run, err := dispatch(ctx, current, ready, task)
		request.message = dispatchMessage{run: run, queued: queued, err: err}
		close(request.done)
	}()
	return func() tea.Msg {
		<-request.done
		return request.message
	}
}

func (m *monitor) submitting() bool {
	return m.inflight != nil
}

func (m *monitor) updateInput(message tea.Msg) tea.Cmd {
	if m.picker != nil {
		return m.picker.update(message)
	}
	var command tea.Cmd
	if m.editor.Focused() {
		if m.inflight != nil {
			return nil
		}
		if m.mode.normal {
			if _, paste := message.(tea.PasteMsg); paste {
				return nil
			}
		}
		m.editor, command = m.editor.Update(message)
	} else {
		m.table, command = m.table.Update(message)
	}
	return command
}

func (m *monitor) updateJobs(message jobsMessage) tea.Cmd {
	if message.round != m.round {
		return nil
	}
	m.run.jobs = message.jobs
	m.cleanFinishedResults()
	if message.err != nil {
		m.notice = message.err.Error()
	} else {
		m.rows, m.run.session = message.rows, message.session
		if m.agent == "" {
			if name := attachedAgent(m.rows); name != "" {
				m.setAgent(name)
			}
		}
	}
	interval := pollInterval
	if m.hasQueuedWork() {
		interval = queuePollInterval
	}
	tick := tea.Tick(interval, func(time.Time) tea.Msg { return refreshMessage{round: message.round} })
	if drain := m.drainQueue(); drain != nil {
		return tea.Batch(tick, drain)
	}
	return tick
}

type (
	jobsMessage struct {
		round   int
		jobs    []job
		rows    []worktreeStatus
		session string
		err     error
	}
	rexUpdateMessage struct{ update rexWatchUpdate }
	refreshMessage   struct{ round int }
	signalMessage    struct{ err error }
	dispatchMessage  struct {
		run       batchRun
		queued    []queuedItem
		fromQueue bool
		err       error
	}
)

type submission struct {
	done    chan struct{}
	message dispatchMessage
}

func inputTask(text, agent string) (Task, error) {
	if command, ok := strings.CutPrefix(text, "!"); ok {
		if strings.TrimSpace(command) == "" {
			return Task{}, errors.New("enter a shell command after the ! prefix")
		}
		return Task{Shell: command}, nil
	}
	return Task{Agent: agent, Prompt: text}, nil
}

func readDashboard(ctx context.Context, run batchRun, observer paneObserver, label string, members []timber.WorktreeRef) ([]worktreeStatus, string, error) {
	if run.session == "" {
		session, err := locateBatchSession(ctx, run, label, "")
		if err != nil {
			return nil, "", err
		}
		run.session = session.id
		observer, err = run.observer(ctx)
		if err != nil {
			return nil, "", err
		}
		if session.legacy {
			rows, err := observeWorktrees(ctx, observer, members, session.agents)
			return rows, "", err
		}
	}
	rows, err := observeWorktrees(ctx, observer, members, nil)
	return rows, run.session, err
}

func attachedAgent(rows []worktreeStatus) string {
	var name string
	for _, row := range rows {
		if row.agent.agent == "" {
			continue
		}
		if name == "" {
			name = row.agent.agent
			continue
		}
		if name != row.agent.agent {
			return ""
		}
	}
	return name
}

func commandsPending(jobs []job, targets []timber.WorktreeRef) bool {
	for _, item := range jobs {
		if item.agent {
			continue
		}
		if item.done {
			continue
		}
		if slices.ContainsFunc(targets, func(target timber.WorktreeRef) bool { return target.Repo == item.repo }) {
			return true
		}
	}
	return false
}

func dashboardJobs(jobs, previous []job) []job {
	previousJobs := make(map[string]job)
	for _, item := range previous {
		previousJobs[item.block] = item
	}
	for i := range jobs {
		item := &jobs[i]
		if !item.agent {
			continue
		}
		if item.block != "" && !item.ownsWorker() {
			if old, ok := previousJobs[item.block]; ok {
				item.socket, item.result, item.exited = old.socket, old.result, old.exited
			}
		}
	}
	return jobs
}

func mergeDashboardJobs(jobs, previous []job) []job {
	jobs = dashboardJobs(jobs, previous)
	for _, old := range previous {
		if !slices.ContainsFunc(jobs, old.sameLane) {
			jobs = append(jobs, old)
		}
	}
	return jobs
}

func renderJobs(jobs []job) string {
	table := display.NewOutputTable("Repo", "Status", "Error Details").BorderRow(true)
	for _, item := range jobs {
		status, detail := "working", "none"
		if item.err != nil {
			status, detail = display.WarningStyle.Render("error"), ansi.Strip(item.err.Error())
		} else if item.state == "blocked" {
			status = display.WarningStyle.Render("blocked")
		} else if item.sent {
			status = display.StatusStyle.Render("sent")
		} else if item.done {
			status = display.StatusStyle.Render("done")
		}
		table.Row(item.repo, status, detail)
	}
	return table.String()
}

func pending(jobs []job) bool {
	for _, item := range jobs {
		if !item.done {
			return true
		}
	}
	return false
}

func jobFailures(jobs []job) error {
	var failures int
	for _, item := range jobs {
		if item.err != nil {
			failures++
		}
	}
	if failures == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d batch jobs failed", failures, len(jobs))
}
