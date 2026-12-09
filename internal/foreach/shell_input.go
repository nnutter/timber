package foreach

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

var rexCursorPosition = regexp.MustCompile(`\x1b\[([0-9]+);([0-9]+)H$`)

func dispatchShellInput(ctx context.Context, run batchRun, block, directory, command string, fresh bool) (bool, error) {
	tracked, err := waitForShellInput(ctx, run, block, directory, fresh)
	if err != nil {
		return false, err
	}
	if run.herdr.active() {
		return tracked, run.herdr.runInput(ctx, block, command)
	}
	input, err := pasteTerminalInput(ctx, run, block, command)
	if err != nil {
		return false, err
	}
	return tracked, writeTerminalInput(ctx, run, block, input)
}

func waitForShellInput(ctx context.Context, run batchRun, block, directory string, fresh bool) (bool, error) {
	if !fresh {
		return checkShellInput(ctx, run, block, directory, false)
	}
	marker := filepath.Join(filepath.Dir(commandTabSocket(run.tabKey(block))), shellInputMarker)
	probeDelay := processProbeInitial
	nextProbe := time.Now().Add(probeDelay)
	lastErr := errors.New("waiting for the shell prompt to become ready")
	for {
		if _, err := os.Stat(marker); err == nil {
			tracked, err := checkShellMarker(ctx, run, block, directory)
			if err == nil {
				return tracked, nil
			}
			lastErr = err
		} else if !time.Now().Before(nextProbe) {
			err := checkFallbackShellInput(ctx, run, block, true)
			if err == nil {
				return false, nil
			}
			lastErr = err
			probeDelay = nextWaitDelay(probeDelay, waitBackoffMax)
			nextProbe = time.Now().Add(probeDelay)
		}
		if err := waitDelay(ctx, localWaitInterval); err != nil {
			return false, lastErr
		}
	}
}

func checkShellInput(ctx context.Context, run batchRun, block, directory string, fresh bool) (bool, error) {
	marker := filepath.Join(filepath.Dir(commandTabSocket(run.tabKey(block))), shellInputMarker)
	if _, err := os.Stat(marker); err == nil {
		return checkShellMarker(ctx, run, block, directory)
	}
	return false, checkFallbackShellInput(ctx, run, block, fresh)
}

func checkShellMarker(ctx context.Context, run batchRun, block, directory string) (bool, error) {
	ready, err := sendTabCommand(ctx, run.tabKey(block), tabCommand{Directory: directory, CheckPrompt: true})
	if err != nil {
		return false, err
	}
	if !ready {
		return false, errors.New("the shell is unavailable")
	}
	return true, nil
}

func checkFallbackShellInput(ctx context.Context, run batchRun, block string, fresh bool) error {
	var process terminalProcess
	if err := run.process(ctx, block, &process); err != nil {
		return err
	}
	if !foregroundShell(process) {
		return errors.New("the command pane is busy or its shell has exited")
	}
	if fresh && isZsh(process.Foreground) {
		return errors.New("waiting for the Zsh prompt to become ready")
	}
	if run.herdr.desktop != nil {
		// Core checks for unfinished input before each send.
		return nil
	}
	if run.herdr.active() {
		return run.herdr.checkPrompt(ctx, block)
	}
	return checkOlderPrompt(ctx, run, block)
}

func isZsh(process *terminalProcessInfo) bool {
	if process == nil {
		return false
	}
	return process.Name == "zsh"
}

func foregroundShell(process terminalProcess) bool {
	if process.Foreground == nil {
		return false
	}
	switch process.Foreground.Name {
	case "zsh", "bash", "sh", "dash", "ash", "ksh", "fish", "tcsh":
		return true
	default:
		return false
	}
}

func checkOlderPrompt(ctx context.Context, run batchRun, block string) error {
	var screen struct {
		Content string `json:"content"`
	}
	if err := run.blockCall(ctx, block, &screen, "format", `{"format":"vt","trim":true,"extra_cursor":true}`); err != nil {
		return err
	}
	cursor := rexCursorPosition.FindStringSubmatch(screen.Content)
	if len(cursor) == 0 {
		return errors.New("could not verify an empty prompt in the older Rex pane")
	}
	// Older workers could leave the shell at the start of a blank line under
	// their output. An intact prompt usually ends with a prompt character.
	text := ansi.Strip(screen.Content)
	if emptyShellLine(text, cursor[2]) {
		return nil
	}
	return errors.New("finish or clear the command line in the older Rex pane before sending a command")
}

func emptyShellLine(text, column string) bool {
	if column == "1" {
		return true
	}
	if !strings.HasSuffix(text, " ") {
		return false
	}
	return hasShellPromptSuffix(strings.TrimSpace(text))
}

func hasShellPromptSuffix(text string) bool {
	return strings.HasSuffix(text, "$") || strings.HasSuffix(text, "%") || strings.HasSuffix(text, "#") || strings.HasSuffix(text, ">") || strings.HasSuffix(text, "❯")
}

func refreshShellJob(ctx context.Context, observer paneObserver, item *job) bool {
	records, err := observer.statuses(ctx, item.block)
	if err != nil {
		return false
	}
	for _, record := range records {
		if record.ID != "timber" || record.Updated.Before(item.shellAt) {
			continue
		}
		switch record.State {
		case "done":
			item.done, item.sent = true, false
			return true
		case "error":
			item.done, item.sent = true, false
			item.err = errors.New(record.Message)
			return true
		}
	}
	return false
}
