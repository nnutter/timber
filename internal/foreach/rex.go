package foreach

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nnutter/timber/internal/timber"
)

// Command builds an orchestrator client command in Timber's environment.
type Command func(context.Context, string, ...string) *exec.Cmd

// Task is either a command or a prompt for an interactive agent.
type Task struct {
	Arguments []string
	Agent     string
	Prompt    string
	Shell     string
}

// AgentNames lists the agents supported by foreach.
func AgentNames() []string {
	return []string{"antigravity", "claude", "codex", "grok", "muse", "pi"}
}

func (t Task) arguments() []string {
	switch t.Agent {
	case "":
		return t.Arguments
	case "antigravity":
		return []string{t.Agent, "--prompt-interactive=" + t.Prompt}
	default:
		return []string{t.Agent, "--", t.Prompt}
	}
}

func (t Task) empty() bool {
	if t.Agent != "" {
		return false
	}
	if t.Shell != "" {
		return false
	}
	return len(t.Arguments) == 0
}

type job struct {
	repo      string
	agent     bool
	block     string
	socket    string
	statusID  string
	result    string
	state     string
	err       error
	done      bool
	exited    bool
	sent      bool
	followUp  bool
	sawActive bool
	shellAt   time.Time
	agentAt   time.Time
}

func (j job) interruptibleShell(sig syscall.Signal) bool {
	if j.done {
		return false
	}
	return j.tracksShell() && isInterrupt(sig)
}

func (j job) liveWorker() bool {
	if !j.ownsWorker() {
		return false
	}
	return !j.exited
}

func (j job) ownsWorker() bool { return j.socket != "" }

func (j job) sameLane(other job) bool {
	if j.repo != other.repo {
		return false
	}
	return j.agent == other.agent
}

func (j job) tracksShell() bool { return !j.shellAt.IsZero() }

type paneObserver interface {
	agentState(ctx context.Context, block string) (string, bool)
	process(ctx context.Context, block string, process *terminalProcess) error
	statuses(ctx context.Context, block string) ([]programStatus, error)
	worktreePanes(ctx context.Context) (map[string]worktreePanes, error)
}

type batchRun struct {
	command Command
	herdr   herdrClient
	session string
	jobs    []job
	queue   []queuedItem
	results string
	panes   map[string]worktreePanes
}

func (r batchRun) agentState(ctx context.Context, block string) (string, bool) {
	if !r.herdr.active() {
		return "", false
	}
	return r.herdr.observeAgent(ctx, block, "").state, true
}

func (r batchRun) blockCall(ctx context.Context, block string, result any, method string, args ...string) error {
	options := []string{"call", "-s", r.session, "-b", block, "--autostart=false", method}
	return r.call(ctx, result, "block", append(options, args...)...)
}

func (r batchRun) call(ctx context.Context, result any, operation string, args ...string) error {
	command := r.command(ctx, "rex", append([]string{operation}, args...)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	raw, err := command.Output()
	if err != nil {
		return fmt.Errorf("rex %s: %w %s", operation, err, strings.TrimSpace(stderr.String()))
	}
	if result != nil {
		if err := json.Unmarshal(raw, result); err != nil {
			return fmt.Errorf("decode rex %s response: %w", operation, err)
		}
	}
	return nil
}

func (r *batchRun) dispatchWave(ctx context.Context, label, executable string, members []timber.WorktreeRef, task Task, active map[string]string) []job {
	jobs := make([]job, 0, len(members))
	// Establish the shared session before launching the rest of the wave in parallel.
	for len(members) > 0 {
		if r.session != "" {
			break
		}
		if ctx.Err() != nil {
			return jobs
		}
		jobs = append(jobs, r.submitMember(ctx, label, executable, members[0], task, active))
		members = members[1:]
	}
	if len(members) == 0 {
		return jobs
	}
	if ctx.Err() != nil {
		return jobs
	}
	parallel := make([]job, len(members))
	var workers sync.WaitGroup
	for i, member := range members {
		workers.Go(func() {
			parallel[i] = r.submitMember(ctx, label, executable, member, task, active)
		})
	}
	workers.Wait()
	return append(jobs, parallel...)
}

func (r batchRun) forwardInterrupt(ctx context.Context, jobs []job, sig syscall.Signal) error {
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return errors.Join(context.Cause(ctx), r.signal(signalCtx, jobs, sig))
}

func (r batchRun) hasRexSession() bool {
	if r.herdr.active() {
		return false
	}
	return r.session != ""
}

func (r batchRun) herdrStatusPath(block string) string {
	return filepath.Join(filepath.Dir(commandTabSocket(r.tabKey(block))), "status")
}

func (r batchRun) herdrStatuses(block string) ([]programStatus, error) {
	records, err := readHerdrStatus(r.herdrStatusPath(block))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return records, err
}

func (r *batchRun) launch(ctx context.Context, sessionLabel string, member timber.WorktreeRef, executable string, item job, task Task) (string, error) {
	panes := r.panes[member.Repo]
	role, anchor, direction := commandPaneLabel, panes.agent, "right"
	flag := "--command-tab"
	if task.Agent != "" {
		role, anchor, direction = agentPaneLabel, panes.command, "left"
		flag = "--agent-tab"
	}
	if anchor == "" {
		anchor = panes.anchor
	}
	if r.herdr.active() {
		return launchHerdr(ctx, r, sessionLabel, member, executable, item, task, role, anchor, direction)
	}
	opts := r.windowOptions(sessionLabel, member, anchor, direction)
	opts = append(opts, "--", executable, WorkerCommand, "--status-id", item.statusID, flag, "--result-path", item.result)
	opts = append(opts, member.Path, item.socket, "--")
	opts = append(opts, task.arguments()...)
	window, err := r.newWindow(ctx, r.session == "", opts)
	if err != nil {
		return "", err
	}
	block, err := window.block()
	if err != nil {
		return "", err
	}
	if err := r.call(ctx, nil, "block", "rename", "-s", r.session, block, role); err != nil {
		return block, err
	}
	if task.Agent != "" {
		return block, waitForWorker(ctx, *r, block, item.statusID)
	}
	return block, waitForCommandTab(ctx, *r, block)
}

func (r batchRun) location() string {
	if r.herdr.desktop != nil {
		return "Herdr Desktop space"
	}
	if r.herdr.active() {
		return "Herdr workspace"
	}
	return "Rex session"
}

func (r *batchRun) newWindow(ctx context.Context, first bool, opts []string) (rexWindow, error) {
	if first {
		var session rexSession
		if err := r.call(ctx, &session, opts[0], opts[1:]...); err != nil {
			return rexWindow{}, err
		}
		r.session = session.ID
		if r.session == "" {
			return rexWindow{}, errors.New("missing session ID in Rex response")
		}
		if len(session.Windows) != 1 {
			return rexWindow{}, errors.New("missing initial window in Rex response")
		}
		return session.Windows[0], nil
	}
	var window rexWindow
	err := r.call(ctx, &window, opts[0], opts[1:]...)
	return window, err
}

func (r batchRun) observer(ctx context.Context) (paneObserver, error) {
	if r.hasRexSession() {
		return fetchRexSnapshot(ctx, r)
	}
	return newCachedObserver(r), nil
}

func (r *batchRun) prepare(ctx context.Context, label, agent string) (map[string]string, error) {
	id, err := findBatchSession(ctx, *r, label, agent)
	if err != nil {
		return nil, err
	}
	r.session = id
	active, err := r.preparePanes(ctx, agent)
	if err != nil {
		return nil, err
	}
	if r.results == "" {
		r.results, err = os.MkdirTemp("", "timber-foreach-")
		if err != nil {
			return nil, fmt.Errorf("create foreach results directory: %w", err)
		}
	}
	return active, nil
}

func (r *batchRun) preparePanes(ctx context.Context, agent string) (map[string]string, error) {
	if r.hasRexSession() {
		snapshot, err := fetchRexSnapshot(ctx, *r)
		if err != nil {
			return nil, err
		}
		r.panes = snapshot.panes
		if agent == "" {
			return nil, nil
		}
		return snapshot.activeAgents()
	}
	var err error
	r.panes, err = findWorktreePanes(ctx, *r)
	if err != nil {
		return nil, err
	}
	if agent == "" {
		return nil, nil
	}
	return findAgents(ctx, *r)
}

func (r batchRun) process(ctx context.Context, block string, process *terminalProcess) error {
	if r.herdr.active() {
		return r.herdr.process(ctx, block, process)
	}
	return r.blockCall(ctx, block, process, "process")
}

func (r batchRun) recordAgentBaseline(ctx context.Context, block string, item *job) {
	if r.herdr.active() {
		item.sawActive = r.herdr.observeAgent(ctx, block, "").state == "working"
		return
	}
	records, err := r.statuses(ctx, block)
	if err != nil {
		return
	}
	_, reported := agentRecords(records)
	item.agentAt = reported.Updated
}

func (r batchRun) refresh(ctx context.Context, jobs []job) []job {
	observer, err := r.observer(ctx)
	if err != nil {
		observer = newCachedObserver(r)
	}
	return refreshJobs(ctx, observer, jobs)
}

func (r batchRun) sendKey(ctx context.Context, block, key string) error {
	if desktop := r.herdr.desktop; desktop != nil {
		return desktop.decode(ctx, nil, desktop.core, "keys", block, key)
	}
	if r.herdr.active() {
		return r.herdr.call(ctx, nil, "pane", "send-keys", block, key)
	}
	return r.call(ctx, nil, "send-key", "-s", r.session, "-b", block, "--autostart=false", key)
}

func (r batchRun) signal(ctx context.Context, jobs []job, sig syscall.Signal) error {
	results := slices.Clone(jobs)
	var workers sync.WaitGroup
	for i := range results {
		item := &results[i]
		if item.liveWorker() {
			workers.Go(func() { item.err = signalWorker(ctx, item.socket, sig) })
			continue
		}
		if item.interruptibleShell(sig) {
			workers.Go(func() { item.err = r.sendKey(ctx, item.block, "ctrl+c") })
		}
	}
	workers.Wait()
	return signalFailures(results)
}

func (r batchRun) statuses(ctx context.Context, block string) ([]programStatus, error) {
	if r.herdr.active() {
		return r.herdrStatuses(block)
	}
	var status struct {
		Records []programStatus `json:"records"`
	}
	err := r.blockCall(ctx, block, &status, "program_status")
	return status.Records, err
}

func (r *batchRun) submit(ctx context.Context, label string, member timber.WorktreeRef, executable string, item *job, task Task, active string) {
	if task.Shell != "" {
		r.submitShell(ctx, label, member, executable, item, task.Shell)
		return
	}
	if active != "" {
		item.block, item.socket, item.result = active, "", ""
		item.followUp = true
		r.recordAgentBaseline(ctx, active, item)
		item.err = sendPrompt(ctx, *r, active, task.Prompt)
		if item.err != nil {
			item.done = true
		}
		return
	}
	panes := r.panes[member.Repo]
	block := panes.command
	if task.Agent != "" {
		block = panes.agent
	}
	if block != "" {
		request := tabCommand{Directory: member.Path, Signal: item.socket, Result: item.result, Arguments: task.arguments(), StatusID: item.statusID}
		sent, err := sendTabCommand(ctx, r.tabKey(block), request)
		if err != nil {
			item.block, item.err, item.done, item.result = block, err, true, ""
			return
		}
		if sent {
			item.block = block
			return
		}
	}
	item.block, item.err = r.launch(ctx, label, member, executable, *item, task)
	if item.err != nil {
		item.done, item.result = true, ""
	}
}

func (r *batchRun) submitMember(ctx context.Context, label, executable string, member timber.WorktreeRef, task Task, active map[string]string) job {
	token := rand.Text()
	item := job{
		repo:     member.Repo,
		agent:    task.Agent != "",
		socket:   filepath.Join(os.TempDir(), "timber-"+token, "s"),
		statusID: "timber",
		result:   filepath.Join(r.results, token),
	}
	if task.Agent != "" {
		item.statusID = agentStatusID(task.Agent, member.Path)
	}
	// Let an in-flight launch return its terminal ID so an OS signal
	// can reach a worker started just before the interruption.
	launchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	r.submit(launchCtx, label, member, executable, &item, task, active[item.statusID])
	return item
}

func (r *batchRun) submitShell(ctx context.Context, label string, member timber.WorktreeRef, executable string, item *job, command string) {
	item.block = r.panes[member.Repo].command
	item.socket, item.result, item.done = "", "", true
	if item.block != "" {
		var process terminalProcess
		if item.err = r.process(ctx, item.block, &process); item.err != nil {
			return
		}
		if process.LastExit != nil {
			item.block = ""
		}
	}
	fresh := item.block == ""
	if fresh {
		item.block, item.err = r.launch(ctx, label, member, executable, *item, Task{})
		if item.err != nil {
			return
		}
	}
	sentAt := time.Now()
	tracked, err := dispatchShellInput(ctx, *r, item.block, member.Path, command, fresh)
	item.err, item.sent = err, err == nil
	if err != nil {
		return
	}
	if tracked {
		item.shellAt, item.done = sentAt, false
	}
}

func (r batchRun) tabKey(block string) string {
	if desktop := r.herdr.desktop; desktop != nil {
		return desktop.key + block
	}
	if r.herdr.active() {
		return "herdr:" + r.herdr.socket + ":" + block
	}
	return block
}

func (r batchRun) windowOptions(sessionLabel string, member timber.WorktreeRef, anchor, direction string) []string {
	opts := []string{"window", "new", "-s", r.session, "--focus=false"}
	first := r.session == ""
	if first {
		opts = []string{"new", "--window", member.Repo}
	}
	if anchor != "" {
		return []string{"split", "-s", r.session, "-b", anchor, "--split=" + direction, "--cwd", member.Path, "--keep-open", "--shell=none", "--json"}
	}
	opts = append(opts, "--cwd", member.Path, "--keep-open", "--shell=none", "--json")
	label := member.Repo
	if first {
		label = sessionLabel
	} else if strings.HasPrefix(label, "-") {
		label = "@" + label
	}
	return append(opts, label)
}

func (r batchRun) worktreePanes(ctx context.Context) (map[string]worktreePanes, error) {
	return findWorktreePanes(ctx, r)
}

func jobError(ctx context.Context, observer paneObserver, item *job, exit terminalExit) error {
	fallback := cmp.Or(exit.Error, fmt.Sprintf("exit status %d", exit.Code))
	statuses, err := observer.statuses(ctx, item.block)
	if err == nil {
		for _, status := range statuses {
			if status.ID == item.statusID {
				return errors.New(cmp.Or(status.Message, fallback))
			}
		}
	}
	return errors.New(fallback)
}

func refreshJobs(ctx context.Context, observer paneObserver, jobs []job) []job {
	return updateJobs(jobs, func(item *job) {
		if item.tracksShell() && refreshShellJob(ctx, observer, item) {
			return
		}
		if readJobResult(item) {
			return
		}
		var process terminalProcess
		err := observer.process(ctx, item.block, &process)
		if ctx.Err() != nil {
			return
		}
		if readJobResult(item) {
			return
		}
		if err != nil {
			item.done, item.exited, item.err = true, true, err
			return
		}
		if process.LastExit != nil {
			item.done, item.exited, item.sent = true, true, false
			if process.LastExit.Code != 0 {
				item.err = jobError(ctx, observer, item, *process.LastExit)
			}
			return
		}
		if item.agent {
			refreshAgentJob(ctx, observer, item, process)
		}
	})
}

func signalFailures(results []job) error {
	var failures []error
	for _, item := range results {
		if item.err == nil {
			continue
		}
		if !item.liveWorker() && !item.tracksShell() {
			continue
		}
		if item.done && workerExitedError(item.err) {
			continue
		}
		failures = append(failures, fmt.Errorf("signal %s: %w", item.repo, item.err))
	}
	return errors.Join(failures...)
}

type rexWindow struct {
	Blocks []string `json:"block_ids"`
}

type rexSession struct {
	ID      string      `json:"session_id"`
	Windows []rexWindow `json:"initial_windows"`
}

func startBatch(ctx context.Context, run batchRun, root, name string, members []timber.WorktreeRef, task Task) (batchRun, error) {
	executable, err := os.Executable()
	if err != nil {
		return batchRun{}, fmt.Errorf("find Timber executable: %w", err)
	}
	label := batchLabel(name)
	lock, err := lockBatchSession(ctx, root, label)
	if err != nil {
		return run, err
	}
	defer func() { _ = lock.Close() }()
	active, err := run.prepare(ctx, label, task.Agent)
	if err != nil {
		return run, err
	}
	run.jobs = append(run.jobs, run.dispatchWave(ctx, label, executable, members, task, active)...)
	return run, nil
}

type programStatus struct {
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Message string    `json:"msg"`
	App     string    `json:"app"`
	Updated time.Time `json:"updated_at"`
}

type terminalProcess struct {
	LastExit   *terminalExit        `json:"last_exit"`
	Child      *terminalProcessInfo `json:"child"`
	Foreground *terminalProcessInfo `json:"foreground"`
}

type terminalProcessInfo struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

func (p terminalProcess) running() bool {
	if p.LastExit != nil {
		return false
	}
	return p.Child != nil
}

type terminalExit struct {
	Code  int    `json:"exit_code"`
	Error string `json:"error"`
}

func workerExitedError(err error) bool {
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}

func isInterrupt(sig syscall.Signal) bool { return sig == syscall.SIGINT }

func cleanResults(path string) {
	if path != "" {
		_ = os.RemoveAll(path)
	}
}

func readJobResult(item *job) bool {
	if item.result == "" {
		return false
	}
	message, err := os.ReadFile(item.result)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if len(message) != 0 {
		err = errors.Join(err, errors.New(string(message)))
	}
	item.done, item.exited, item.err = true, true, err
	return true
}

func signalWorker(ctx context.Context, socket string, sig syscall.Signal) error {
	// Rex can return the terminal before its worker binds the socket.
	retry := time.NewTicker(25 * time.Millisecond)
	defer retry.Stop()
	wait := time.NewTimer(750 * time.Millisecond)
	defer wait.Stop()
	for {
		err := sendSignal(ctx, socket, sig)
		if err == nil {
			return nil
		}
		select {
		case <-retry.C:
			continue
		case <-wait.C:
			return err
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (w rexWindow) block() (string, error) {
	if len(w.Blocks) == 1 {
		if id := w.Blocks[0]; id != "" {
			return id, nil
		}
	}
	return "", errors.New("missing terminal block ID in Rex response")
}

func updateJobs(jobs []job, update func(*job)) []job {
	updated := slices.Clone(jobs)
	var workers sync.WaitGroup
	for i := range updated {
		if !updated[i].done {
			workers.Go(func() { update(&updated[i]) })
		}
	}
	workers.Wait()
	return updated
}
