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

// Command builds a Rex client command in Timber's environment.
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
	repo     string
	agent    bool
	block    string
	socket   string
	statusID string
	result   string
	err      error
	done     bool
	sent     bool
	shellAt  time.Time
}

func (j job) ownsWorker() bool { return j.socket != "" }

func (j job) sameLane(other job) bool {
	if j.repo != other.repo {
		return false
	}
	return j.agent == other.agent
}

func (j job) tracksShell() bool { return !j.shellAt.IsZero() }

type rexRun struct {
	command Command
	session string
	jobs    []job
	results string
	panes   map[string]worktreePanes
}

type rexWindow struct {
	Blocks []string `json:"block_ids"`
}

type rexSession struct {
	ID      string      `json:"session_id"`
	Windows []rexWindow `json:"initial_windows"`
}

func startRex(ctx context.Context, command Command, root, name string, members []timber.WorktreeRef, task Task) (rexRun, error) {
	executable, err := os.Executable()
	if err != nil {
		return rexRun{}, fmt.Errorf("find Timber executable: %w", err)
	}
	run := rexRun{command: command}
	label := batchLabel(name)
	lock, err := lockRexSession(ctx, root, label)
	if err != nil {
		return run, err
	}
	defer func() { _ = lock.Close() }()
	active, err := run.prepare(ctx, label, task.Agent)
	if err != nil {
		return run, err
	}
	for _, member := range members {
		if ctx.Err() != nil {
			break
		}
		token := rand.Text()
		item := job{
			repo:     member.Repo,
			agent:    task.Agent != "",
			socket:   filepath.Join(os.TempDir(), "timber-"+token, "s"),
			statusID: "timber",
		}
		// Let a launch already sent to Rex return its block ID so an OS signal
		// can reach a worker started just before the interruption.
		launchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		item.result = filepath.Join(run.results, token)
		if task.Agent != "" {
			item.statusID = agentStatusID(task.Agent, member.Path)
		}
		run.submit(launchCtx, label, member, executable, &item, task, active[item.statusID])
		cancel()
		run.jobs = append(run.jobs, item)
	}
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

func (r rexRun) blockCall(ctx context.Context, block string, result any, method string, args ...string) error {
	options := []string{"call", "-s", r.session, "-b", block, "--autostart=false", method}
	return r.call(ctx, result, "block", append(options, args...)...)
}

func (r rexRun) call(ctx context.Context, result any, operation string, args ...string) error {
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

func (r rexRun) forwardInterrupt(ctx context.Context, jobs []job, sig syscall.Signal) error {
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return errors.Join(context.Cause(ctx), r.signal(signalCtx, jobs, sig))
}

func (r rexRun) jobError(ctx context.Context, item *job, exit terminalExit) error {
	fallback := cmp.Or(exit.Error, fmt.Sprintf("exit status %d", exit.Code))
	statuses, err := r.statuses(ctx, item.block)
	if err == nil {
		for _, status := range statuses {
			if status.ID == item.statusID {
				return errors.New(cmp.Or(status.Message, fallback))
			}
		}
	}
	return errors.New(fallback)
}

func (r *rexRun) launch(ctx context.Context, sessionLabel string, member timber.WorktreeRef, executable string, item job, task Task) (string, error) {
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

func (r *rexRun) newWindow(ctx context.Context, first bool, opts []string) (rexWindow, error) {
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

func (r *rexRun) prepare(ctx context.Context, label, agent string) (map[string]string, error) {
	id, err := findBatchSession(ctx, *r, label, agent)
	if err != nil {
		return nil, err
	}
	r.session = id
	r.panes, err = findWorktreePanes(ctx, *r)
	if err != nil {
		return nil, err
	}
	var active map[string]string
	if agent != "" {
		active, err = findAgents(ctx, *r)
		if err != nil {
			return nil, err
		}
	}
	r.results, err = os.MkdirTemp("", "timber-foreach-")
	if err != nil {
		return nil, fmt.Errorf("create foreach results directory: %w", err)
	}
	return active, nil
}

func (r rexRun) refresh(ctx context.Context, jobs []job) []job {
	return updateJobs(jobs, func(item *job) {
		if item.tracksShell() && refreshShellJob(ctx, r, item) {
			return
		}
		var process terminalProcess
		err := r.blockCall(ctx, item.block, &process, "process")
		if ctx.Err() != nil {
			return
		}
		if readJobResult(item) {
			return
		}
		if err != nil {
			item.done, item.err = true, err
			return
		}
		if process.LastExit == nil {
			return
		}
		item.done = true
		item.sent = false
		if process.LastExit.Code != 0 {
			item.err = r.jobError(ctx, item, *process.LastExit)
		}
	})
}

func (r rexRun) signal(ctx context.Context, jobs []job, sig syscall.Signal) error {
	results := updateJobs(jobs, func(item *job) {
		if item.ownsWorker() {
			item.err = signalWorker(ctx, item.socket, sig)
		} else if item.tracksShell() && isInterrupt(sig) {
			item.err = r.call(ctx, nil, "send-key", "-s", r.session, "-b", item.block, "--autostart=false", "ctrl+c")
		}
	})
	var failures []error
	for _, item := range results {
		if item.done {
			continue
		}
		if !item.ownsWorker() && !item.tracksShell() {
			continue
		}
		if item.err != nil {
			failures = append(failures, fmt.Errorf("signal %s: %w", item.repo, item.err))
		}
	}
	return errors.Join(failures...)
}

func (r rexRun) statuses(ctx context.Context, block string) ([]programStatus, error) {
	var status struct {
		Records []programStatus `json:"records"`
	}
	err := r.blockCall(ctx, block, &status, "program_status")
	return status.Records, err
}

func (r *rexRun) submit(ctx context.Context, label string, member timber.WorktreeRef, executable string, item *job, task Task, active string) {
	if task.Shell != "" {
		r.submitShell(ctx, label, member, executable, item, task.Shell)
		return
	}
	if active != "" {
		item.block, item.socket, item.result, item.done = active, "", "", true
		item.err = sendPrompt(ctx, *r, active, task.Prompt)
		item.sent = item.err == nil
		return
	}
	panes := r.panes[member.Repo]
	block := panes.command
	if task.Agent != "" {
		block = panes.agent
	}
	if block != "" {
		request := tabCommand{Directory: member.Path, Signal: item.socket, Result: item.result, Arguments: task.arguments(), StatusID: item.statusID}
		sent, err := sendTabCommand(ctx, block, request)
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

func (r *rexRun) submitShell(ctx context.Context, label string, member timber.WorktreeRef, executable string, item *job, command string) {
	item.block = r.panes[member.Repo].command
	item.socket, item.result, item.done = "", "", true
	if item.block != "" {
		var process terminalProcess
		if item.err = r.blockCall(ctx, item.block, &process, "process"); item.err != nil {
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

func (r rexRun) windowOptions(sessionLabel string, member timber.WorktreeRef, anchor, direction string) []string {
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
	item.done, item.err = true, err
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
