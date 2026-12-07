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

const pollInterval = time.Second

// Run dispatches jobs to a dedicated batch session. An interactive caller can
// submit more jobs from the dashboard until they leave it.
func Run(ctx context.Context, command Command, root, name, orchestrator string, members []timber.WorktreeRef, task Task, input io.Reader, output io.Writer) error {
	backend := batchRun{command: command}
	if orchestrator == "herdr" {
		client, err := newHerdrClient(ctx, command)
		if err != nil {
			return err
		}
		backend.herdr = client
	}
	run, err := initialRun(ctx, backend, root, name, members, task, input)
	if err != nil {
		return err
	}
	defer func() { cleanResults(run.results) }()
	if sig, ok := process.InterruptSignal(ctx); ok {
		return run.forwardInterrupt(ctx, run.jobs, sig)
	}
	dispatch := func(ctx context.Context, targets []timber.WorktreeRef, next Task) (batchRun, error) {
		return startBatch(ctx, backend, root, name, targets, next)
	}
	run, detached, watchErr := watch(ctx, run, batchLabel(name), members, task.Agent, dispatch, input, output)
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

func initialRun(ctx context.Context, run batchRun, root, name string, members []timber.WorktreeRef, task Task, input io.Reader) (batchRun, error) {
	if !task.empty() {
		return startBatch(ctx, run, root, name, members, task)
	}
	if !terminal.IsInteractive(input) {
		return batchRun{}, errors.New("foreach dashboard requires a terminal; pass a command or an agent prompt for redirected input")
	}
	return run, nil
}

func watch(ctx context.Context, run batchRun, label string, members []timber.WorktreeRef, agent string, dispatch func(context.Context, []timber.WorktreeRef, Task) (batchRun, error), input io.Reader, output io.Writer) (batchRun, bool, error) {
	if !terminal.IsInteractive(input) {
		run.jobs = watchText(ctx, run)
		return run, false, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
		agent:     agent,
		dispatch:  dispatch,
		editor:    editor,
		height:    24,
		table:     viewport.New(viewport.WithWidth(80), viewport.WithHeight(20)),
	})
	screen.run.jobs = dashboardJobs(run.jobs, nil)
	for _, member := range members {
		screen.rows = append(screen.rows, worktreeStatus{repo: member.Repo, agent: paneStatus{state: "idle"}, command: paneStatus{state: "idle"}})
	}
	_, err := tea.NewProgram(screen, tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(input), tea.WithOutput(output)).Run()
	cancel()
	if screen.inflight != nil {
		<-screen.inflight.done
		screen.accept(screen.inflight.message)
	}
	for _, previous := range screen.previous {
		cleanResults(previous)
	}
	return screen.run, screen.detached, err
}

func watchText(ctx context.Context, run batchRun) []job {
	jobs := run.jobs
	for pending(jobs) {
		jobs = run.refresh(ctx, jobs)
		if !pending(jobs) {
			break
		}
		select {
		case <-ctx.Done():
			return jobs
		case <-time.After(pollInterval):
		}
	}
	return jobs
}

type monitor struct {
	run       batchRun
	label     string
	members   []timber.WorktreeRef
	selection worktreeSelection
	rows      []worktreeStatus
	ctx       context.Context
	agent     string
	dispatch  func(context.Context, []timber.WorktreeRef, Task) (batchRun, error)
	editor    textarea.Model
	mode      promptMode
	table     viewport.Model
	height    int
	notice    string
	round     int
	inflight  *submission
	detached  bool
	previous  []string
	picker    *agentPicker
}

type (
	jobsMessage struct {
		round   int
		jobs    []job
		rows    []worktreeStatus
		session string
		err     error
	}
	refreshMessage  struct{ round int }
	signalMessage   struct{ err error }
	dispatchMessage struct {
		run batchRun
		err error
	}
)

type submission struct {
	done    chan struct{}
	message dispatchMessage
}

func (m *monitor) Init() tea.Cmd {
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
	case refreshMessage:
		if message.round == m.round {
			return m, m.refresh()
		}
	case dispatchMessage:
		m.accept(message)
		return m, m.refresh()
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
	m.table.SetContent(renderWorktrees(m.rows, m.run.jobs, m.selection, !m.editor.Focused()))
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
	message.run.jobs = mergeDashboardJobs(message.run.jobs, m.run.jobs)
	if m.run.results != "" {
		m.previous = append(m.previous, m.run.results)
	}
	m.run = message.run
	m.cleanFinishedResults()
	m.editor.Reset()
	m.mode.goTop = false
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
	m.detached = pending(m.run.jobs) || m.submitting()
	return tea.Quit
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
		jobs := run.refresh(ctx, run.jobs)
		rows, session, err := readDashboard(ctx, run, label, members)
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
	if task.Agent == "" && commandsPending(m.run.jobs, targets) {
		m.notice = "Wait for the current commands to finish"
		return nil
	}
	m.round++
	m.notice = "Submitting to Rex…"
	if m.run.herdr.active() {
		m.notice = "Submitting to Herdr…"
	}
	request := new(submission{done: make(chan struct{})})
	m.inflight = request
	ctx, dispatch := m.ctx, m.dispatch
	go func() {
		run, err := dispatch(ctx, targets, task)
		request.message = dispatchMessage{run: run, err: err}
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
	return tea.Tick(pollInterval, func(time.Time) tea.Msg { return refreshMessage{round: message.round} })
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

func readDashboard(ctx context.Context, run batchRun, label string, members []timber.WorktreeRef) ([]worktreeStatus, string, error) {
	if run.session == "" {
		session, err := locateBatchSession(ctx, run, label, "")
		if err != nil {
			return nil, "", err
		}
		run.session = session.id
		if session.legacy {
			rows, err := observeWorktrees(ctx, run, members, session.agents)
			return rows, "", err
		}
	}
	rows, err := observeWorktrees(ctx, run, members, nil)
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
