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
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/nnutter/timber/internal/timber"
)

type herdrClient struct {
	command Command
	socket  string
	desktop *herdrDesktop
}

func (h herdrClient) active() bool {
	if h.desktop != nil {
		return true
	}
	return h.socket != ""
}

func (h herdrClient) call(ctx context.Context, result any, group, action string, args ...string) error {
	raw, err := h.output(ctx, group, action, args...)
	if err != nil {
		return err
	}
	if result != nil {
		response := struct {
			Result any `json:"result"`
		}{Result: result}
		if err := json.Unmarshal(raw, &response); err != nil {
			return fmt.Errorf("decode herdr %s %s response: %w", group, action, err)
		}
	}
	return nil
}

func (h herdrClient) checkPrompt(ctx context.Context, block string) error {
	screen, err := h.output(ctx, "pane", "read", block, "--source", "visible", "--format", "ansi")
	if err != nil {
		return err
	}
	if emptyShellLine(ansi.Strip(string(screen)), "") {
		return nil
	}
	return errors.New("finish or clear the command line in the Herdr pane before sending a command")
}

func (h herdrClient) defaultSocket(ctx context.Context) (string, error) {
	raw, err := h.output(ctx, "status", "server", "--json")
	if err != nil {
		return "", err
	}
	var status struct {
		Running bool   `json:"running"`
		Socket  string `json:"socket"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return "", fmt.Errorf("decode herdr server status: %w", err)
	}
	if !status.Running {
		return "", errors.New("no Herdr TUI server is running at the selected socket")
	}
	if status.Socket == "" {
		return "", errors.New("missing socket path in Herdr server status")
	}
	return status.Socket, nil
}

func (h herdrClient) findWorkspace(ctx context.Context, label string) (string, error) {
	if h.desktop != nil {
		return h.desktop.findSpace(ctx, label)
	}
	var listing struct {
		Workspaces []herdrWorkspace `json:"workspaces"`
	}
	if err := h.call(ctx, &listing, "workspace", "list"); err != nil {
		return "", err
	}
	var id string
	for _, workspace := range listing.Workspaces {
		if workspace.Label != label {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("multiple Herdr workspaces named %q", label)
		}
		id = workspace.ID
	}
	return id, nil
}

func (h herdrClient) observeAgent(ctx context.Context, block, name string) paneStatus {
	if h.desktop != nil {
		terminal, err := h.desktop.terminal(ctx, block)
		if err != nil {
			return paneStatus{state: "unknown", agent: name}
		}
		return paneStatus{state: cmp.Or(string(terminal.Status), "running"), agent: name}
	}
	var response struct {
		Pane herdrPane `json:"pane"`
	}
	if err := h.call(ctx, &response, "pane", "get", block); err != nil {
		return paneStatus{state: "unknown", agent: name}
	}
	if response.Pane.Agent == "" {
		return paneStatus{state: "running", agent: name}
	}
	return paneStatus{state: cmp.Or(response.Pane.AgentStatus, "unknown"), agent: name}
}

func (h herdrClient) output(ctx context.Context, group, action string, args ...string) ([]byte, error) {
	cmd := h.command(ctx, "herdr", append([]string{group, action}, args...)...)
	if h.socket != "" {
		cmd.Env = append(cmd.Environ(), "HERDR_SOCKET_PATH="+h.socket)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("herdr %s %s: %w %s", group, action, err, strings.TrimSpace(stderr.String()))
	}
	return raw, nil
}

func (h herdrClient) process(ctx context.Context, block string, process *terminalProcess) error {
	if h.desktop != nil {
		terminal, err := h.desktop.terminal(ctx, block)
		if err != nil {
			return err
		}
		if terminal.State == "live" {
			process.Child = new(terminalProcessInfo{PID: terminal.PID})
		} else {
			process.LastExit = new(terminalExit{Code: terminal.Exit})
		}
		process.Foreground = terminal.Foreground
		return nil
	}
	var response struct {
		Process struct {
			ShellPID   int                   `json:"shell_pid"`
			Group      int                   `json:"foreground_process_group_id"`
			Foreground []terminalProcessInfo `json:"foreground_processes"`
		} `json:"process_info"`
	}
	if err := h.call(ctx, &response, "pane", "process-info", "--pane", block); err != nil {
		return err
	}
	if response.Process.ShellPID != 0 {
		process.Child = new(terminalProcessInfo{PID: response.Process.ShellPID})
	}
	for _, foreground := range response.Process.Foreground {
		if foreground.PID == response.Process.Group {
			process.Foreground = new(foreground)
			break
		}
	}
	return nil
}

func (h herdrClient) runInput(ctx context.Context, block, input string) error {
	input, err := validateTerminalInput(input)
	if err != nil {
		return err
	}
	if h.desktop != nil {
		return h.desktop.decode(ctx, nil, h.desktop.core, "send", block, "--", input)
	}
	return h.call(ctx, nil, "pane", "run", block, input)
}

func (h herdrClient) waitForPrompt(ctx context.Context, pane string) error {
	ticks := time.Tick(50 * time.Millisecond)
	for {
		err := h.checkPrompt(ctx, pane)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for Herdr shell prompt: %w", err)
		case <-ticks:
		}
	}
}

func (h herdrClient) withDesktop(ctx context.Context) (herdrClient, error) {
	desktop, err := newHerdrDesktop(ctx, h.command)
	if err != nil {
		return herdrClient{}, err
	}
	h.desktop = desktop
	return h, nil
}

func (h herdrClient) worktreePanes(ctx context.Context, workspace string) (map[string]worktreePanes, error) {
	if h.desktop != nil {
		return h.desktop.worktreePanes(ctx, workspace)
	}
	var tabs struct {
		Tabs []herdrTab `json:"tabs"`
	}
	if err := h.call(ctx, &tabs, "tab", "list", "--workspace", workspace); err != nil {
		return nil, err
	}
	var panes struct {
		Panes []herdrPane `json:"panes"`
	}
	if err := h.call(ctx, &panes, "pane", "list", "--workspace", workspace); err != nil {
		return nil, err
	}
	byTab := make(map[string]worktreePanes)
	for _, pane := range panes.Panes {
		target := byTab[pane.Tab]
		target.add(pane.ID, pane.Label)
		byTab[pane.Tab] = target
	}
	byRepo := make(map[string]worktreePanes)
	for _, tab := range tabs.Tabs {
		if target, ok := byTab[tab.ID]; ok {
			if _, duplicate := byRepo[tab.Label]; duplicate {
				return nil, fmt.Errorf("multiple Herdr tabs named %q", tab.Label)
			}
			byRepo[tab.Label] = target
		}
	}
	return byRepo, nil
}

type herdrWorkspace struct {
	ID    string `json:"workspace_id"`
	Label string `json:"label"`
}

type herdrTab struct {
	ID    string `json:"tab_id"`
	Label string `json:"label"`
}

type herdrPane struct {
	ID          string `json:"pane_id"`
	Tab         string `json:"tab_id"`
	Label       string `json:"label"`
	Agent       string `json:"agent"`
	AgentStatus string `json:"agent_status"`
}

func newHerdrClient(ctx context.Context, command Command) (herdrClient, error) {
	environment := command(ctx, "herdr").Environ()
	client := herdrClient{command: command, socket: environmentValue(environment, "HERDR_SOCKET_PATH")}
	if client.socket != "" {
		return client, nil
	}
	if environmentValue(environment, "HC_TERMINAL_ID") != "" {
		return client.withDesktop(ctx)
	}
	socket, err := client.defaultSocket(ctx)
	if err == nil {
		client.socket = socket
		return client, nil
	}
	if command(ctx, "herdr-app").Err != nil {
		return herdrClient{}, err
	}
	return client.withDesktop(ctx)
}

func environmentValue(environment []string, name string) string {
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, name+"="); ok {
			return value
		}
	}
	return ""
}

func launchHerdr(ctx context.Context, r *batchRun, label string, member timber.WorktreeRef, executable string, item job, task Task, role, anchor, direction string) (string, error) {
	if r.herdr.desktop != nil {
		return launchHerdrDesktop(ctx, r, label, member, executable, item, task, anchor, direction)
	}
	pane, err := createHerdrPane(ctx, r, label, member, anchor, direction)
	if err != nil {
		return "", err
	}
	if err := r.herdr.call(ctx, nil, "pane", "rename", pane, role); err != nil {
		return pane, err
	}
	flag := "--command-tab"
	if task.Agent != "" {
		flag = "--agent-tab"
	}
	args := []string{executable, WorkerCommand, "--status-id", item.statusID, flag, "--result-path", item.result, "--herdr-tab", r.tabKey(pane), member.Path, item.socket, "--"}
	args = append(args, task.arguments()...)
	// Submit a short bootstrap command through the shell. The script transports
	// argv without reinterpreting control characters as terminal input.
	script := filepath.Join(r.results, rand.Text()+".sh")
	for i, arg := range args {
		args[i] = quoteShellWord(arg)
	}
	if err := os.WriteFile(script, []byte("exec "+strings.Join(args, " ")+"\n"), 0o600); err != nil {
		return pane, err
	}
	defer func() { _ = os.Remove(script) }()
	if err := r.herdr.waitForPrompt(ctx, pane); err != nil {
		return pane, err
	}
	if err := r.herdr.runInput(ctx, pane, "exec /bin/sh "+quoteShellWord(script)); err != nil {
		return pane, err
	}
	if task.Agent != "" {
		return pane, waitForWorker(ctx, *r, pane, item.statusID)
	}
	return pane, waitForCommandTab(ctx, *r, pane)
}

func quoteShellWord(word string) string {
	return "'" + strings.ReplaceAll(word, "'", "'\\''") + "'"
}

type herdrCreation struct {
	Workspace herdrWorkspace `json:"workspace"`
	Tab       herdrTab       `json:"tab"`
	Root      herdrPane      `json:"root_pane"`
	Pane      herdrPane      `json:"pane"`
}

func createHerdrPane(ctx context.Context, r *batchRun, label string, member timber.WorktreeRef, anchor, direction string) (string, error) {
	var created herdrCreation
	switch {
	case r.session == "":
		if err := r.herdr.call(ctx, &created, "workspace", "create", "--label", label, "--cwd", member.Path, "--no-focus"); err != nil {
			return "", err
		}
		if err := created.validateWorkspace(); err != nil {
			return "", err
		}
		r.session = created.Workspace.ID
		return created.Root.ID, r.herdr.call(ctx, nil, "tab", "rename", created.Tab.ID, member.Repo)
	case anchor == "":
		if err := r.herdr.call(ctx, &created, "tab", "create", "--workspace", r.session, "--label", member.Repo, "--cwd", member.Path, "--no-focus"); err != nil {
			return "", err
		}
		if created.Root.ID == "" {
			return "", errors.New("missing root pane ID in Herdr response")
		}
		return created.Root.ID, nil
	}
	if err := r.herdr.call(ctx, &created, "pane", "split", anchor, "--direction", "right", "--cwd", member.Path, "--no-focus"); err != nil {
		return "", err
	}
	if created.Pane.ID == "" {
		return "", errors.New("missing split pane ID in Herdr response")
	}
	if direction == "left" {
		return created.Pane.ID, r.herdr.call(ctx, nil, "pane", "swap", "--source-pane", created.Pane.ID, "--target-pane", anchor)
	}
	return created.Pane.ID, nil
}

func (c herdrCreation) validateWorkspace() error {
	if slices.Contains([]string{c.Workspace.ID, c.Tab.ID, c.Root.ID}, "") {
		return errors.New("missing workspace, tab, or root pane ID in Herdr response")
	}
	return nil
}

func writeHerdrStatus(path, id, state, message string) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(id+"\n"+state+"\n"+message), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func readHerdrStatus(path string) ([]programStatus, error) {
	if err := checkTabSocketDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	var data bytes.Buffer
	if _, err := data.ReadFrom(file); err != nil {
		return nil, err
	}
	fields := strings.SplitN(data.String(), "\n", 3)
	if len(fields) != 3 {
		return nil, errors.New("invalid foreach pane status")
	}
	return []programStatus{{ID: fields[0], State: fields[1], Message: fields[2], App: "timber", Updated: info.ModTime()}}, nil
}
