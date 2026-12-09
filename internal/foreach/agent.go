package foreach

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
)

func agentStatusID(agent, directory string) string {
	// Use the checkout path so a repo alias or tab rename cannot change the target.
	path, err := filepath.EvalSymlinks(directory)
	if err != nil {
		path = directory
	}
	digest := sha256.Sum256([]byte(agent + "\x00" + path))
	// Rex program status IDs are limited to 32 bytes.
	return fmt.Sprintf("timber-agent-%x", digest[:9])
}

func lockBatchSession(ctx context.Context, root, label string) (*os.File, error) {
	path := filepath.Join(root, fmt.Sprintf(".timber-foreach-%x.lock", sha256.Sum256([]byte(label))))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open foreach session lock: %w", err)
	}
	// Keep the file in place so concurrent callers always lock the same inode.
	ticks := time.Tick(50 * time.Millisecond)
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(fmt.Errorf("lock foreach batch: %w", err), file.Close())
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(context.Cause(ctx), file.Close())
		case <-ticks:
		}
	}
}

func findAgents(ctx context.Context, r batchRun) (map[string]string, error) {
	blocks, err := agentCandidates(ctx, r)
	if err != nil {
		return nil, err
	}
	active := make(map[string]string)
	for _, block := range blocks {
		id, err := activeAgent(ctx, r, block)
		if err != nil {
			return nil, err
		}
		if id == "" {
			continue
		}
		if other := active[id]; other != "" {
			return nil, fmt.Errorf("multiple live agents in terminals %s and %s", other, block)
		}
		active[id] = block
	}
	return active, nil
}

func agentCandidates(ctx context.Context, r batchRun) ([]string, error) {
	if r.session == "" {
		return nil, nil
	}
	var candidates []string
	if r.herdr.active() {
		for _, panes := range r.panes {
			if panes.agent != "" {
				candidates = append(candidates, panes.agent)
			}
		}
		return candidates, nil
	}
	var layout struct {
		Blocks []struct {
			ID      string `json:"block_id"`
			Creator string `json:"creator_name"`
		} `json:"blocks"`
	}
	if err := r.call(ctx, &layout, "block", "ls", "-s", r.session, "--json"); err != nil {
		return nil, err
	}
	for _, block := range layout.Blocks {
		if block.Creator == "com.superlogical.terminal" {
			candidates = append(candidates, block.ID)
		}
	}
	return candidates, nil
}

func activeAgent(ctx context.Context, r batchRun, block string) (string, error) {
	statuses, err := r.statuses(ctx, block)
	if err != nil {
		return "", err
	}
	for _, status := range statuses {
		if status.State != "working" || !strings.HasPrefix(status.ID, "timber-agent-") {
			continue
		}
		var process terminalProcess
		if err := r.process(ctx, block, &process); err != nil {
			return "", err
		}
		if process.running() {
			return status.ID, nil
		}
		break
	}
	return "", nil
}

// Wait until the worker advertises its worktree before unlocking the session.
func waitForWorker(ctx context.Context, r batchRun, block, statusID string) error {
	ticks := time.Tick(50 * time.Millisecond)
	for {
		statuses, err := r.statuses(ctx, block)
		if err != nil {
			return err
		}
		for _, status := range statuses {
			if status.ID == statusID {
				return nil
			}
		}
		var process terminalProcess
		if err := r.process(ctx, block, &process); err != nil {
			return err
		}
		if process.LastExit != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-ticks:
		}
	}
}

func validateTerminalInput(prompt string) (string, error) {
	prompt = strings.ReplaceAll(prompt, "\r\n", "\n")
	for _, char := range prompt {
		switch char {
		case '\n', '\t':
			continue
		}
		if unicode.IsControl(char) {
			return "", errors.New("terminal input contains control characters")
		}
	}
	return prompt, nil
}

func pasteTerminalInput(ctx context.Context, r batchRun, block, prompt string) (string, error) {
	prompt, err := validateTerminalInput(prompt)
	if err != nil {
		return "", err
	}
	var modes struct {
		Modes []struct {
			Name string `json:"name"`
			Set  bool   `json:"set"`
		} `json:"modes"`
	}
	if err := r.blockCall(ctx, block, &modes, "modes"); err != nil {
		return "", err
	}
	for _, mode := range modes.Modes {
		if mode.Name != "bracketed_paste" {
			continue
		}
		if mode.Set {
			return "\x1b[200~" + prompt + "\x1b[201~", nil
		}
		break
	}
	if strings.ContainsAny(prompt, "\n\t") {
		return "", errors.New("the terminal has not enabled bracketed paste for multiline or tabbed input")
	}
	return prompt, nil
}

func sendPrompt(ctx context.Context, r batchRun, block, prompt string) error {
	if r.herdr.desktop != nil {
		return r.herdr.runInput(ctx, block, prompt)
	}
	if r.herdr.active() {
		prompt, err := validateTerminalInput(prompt)
		if err != nil {
			return err
		}
		return r.herdr.call(ctx, nil, "agent", "prompt", block, prompt)
	}
	prompt, err := pasteTerminalInput(ctx, r, block, prompt)
	if err != nil {
		return err
	}
	var process terminalProcess
	if err := r.process(ctx, block, &process); err != nil {
		return err
	}
	if !process.running() {
		return errors.New("the agent exited before the follow-up could be sent")
	}
	return writeTerminalInput(ctx, r, block, prompt)
}

func writeTerminalInput(ctx context.Context, r batchRun, block, input string) error {
	args, err := json.Marshal(map[string]string{"data": input})
	if err != nil {
		return err
	}
	var result struct {
		Written int `json:"bytes_written"`
	}
	if err := r.blockCall(ctx, block, &result, "write", string(args)); err != nil {
		return err
	}
	if result.Written != len(input) {
		return fmt.Errorf("queued %d of %d input bytes in Rex", result.Written, len(input))
	}
	return r.sendKey(ctx, block, "enter")
}

type agentTurnState struct {
	lifecycle programStatus
	reported  programStatus
	herdr     string
}

func refreshAgentJob(ctx context.Context, observer paneObserver, item *job, process terminalProcess) {
	if !process.running() {
		item.done, item.exited, item.sent = true, true, false
		return
	}
	records, err := observer.statuses(ctx, item.block)
	if err != nil {
		return
	}
	lifecycle, reported := agentRecords(records)
	state := agentTurnState{lifecycle: lifecycle, reported: reported}
	if observed, ok := observer.agentState(ctx, item.block); ok {
		state.herdr = observed
	}
	applyAgentTurn(item, state)
}

func applyAgentTurn(item *job, state agentTurnState) bool {
	switch state.lifecycle.State {
	case "done":
		item.done, item.exited, item.sent = true, true, false
		return true
	case "error":
		item.done, item.exited, item.sent = true, true, false
		item.err = errors.New(cmp.Or(state.lifecycle.Message, "agent exited with error"))
		return true
	}
	if state.herdr != "" {
		return applyHerdrAgentTurn(item, state.herdr)
	}
	return applyReportedAgentTurn(item, state.reported)
}

func applyReportedAgentTurn(item *job, reported programStatus) bool {
	if reported.State == "" {
		return false
	}
	if !item.agentAt.IsZero() && !reported.Updated.After(item.agentAt) {
		return false
	}
	switch reported.State {
	case "idle", "done":
		item.done, item.sent = true, false
		return true
	case "blocked":
		item.done, item.sent, item.state = true, false, "blocked"
		return true
	case "error":
		item.done, item.sent = true, false
		item.err = errors.New(cmp.Or(reported.Message, "agent reported error"))
		return true
	default:
		return false
	}
}

func applyHerdrAgentTurn(item *job, state string) bool {
	if item.followUp {
		if !item.sawActive {
			if state == "working" {
				item.sawActive = true
			}
			return false
		}
	}
	switch state {
	case "idle", "done":
		item.done, item.sent = true, false
		return true
	case "blocked":
		item.done, item.sent, item.state = true, false, "blocked"
		return true
	case "error":
		item.done, item.sent, item.err = true, false, errors.New("agent reported error")
		return true
	case "exited":
		item.done, item.exited, item.sent = true, true, false
		return true
	default:
		return false
	}
}
