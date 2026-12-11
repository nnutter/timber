package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber/review"
)

func pickerTerminalEnv(t *testing.T, binDir, launchLog string) []string {
	t.Helper()
	home := t.TempDir()
	return []string{
		"HOME=" + home,
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"TERM=xterm-256color",
		"TEST_LAUNCH_LOG=" + launchLog,
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
	}
}

func TestBareReviewPickerLaunchesTuicrAndLoops(t *testing.T) {
	dir := featureRepo(t)
	binary := buildGitReview(t)
	view, err := (review.Repository{Dir: dir}).Snapshot(t.Context())
	require.NoError(t, err)
	require.Len(t, view.Stacks, 1)

	binDir := t.TempDir()
	launchLog := filepath.Join(t.TempDir(), "launch")
	require.NoError(t, os.WriteFile(
		filepath.Join(binDir, "tuicr"),
		[]byte("#!/bin/sh\nset -eu\nprintf '%s\\n' \"$4\" >> \"$TEST_LAUNCH_LOG\"\n"),
		0o700,
	))

	session := startTerminal(t, binary, dir, pickerTerminalEnv(t, binDir, launchLog))
	session.waitFor(t, "Timber review:")
	session.waitFor(t, "Add feature")
	session.waitFor(t, "enter review")
	session.send(t, "\r")

	wantRange := view.Stacks[0].Base + ".." + view.Stacks[0].Tip + "\n"
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(launchLog)
		if err != nil {
			return false
		}
		return string(data) == wantRange
	}, 10*time.Second, 10*time.Millisecond, "tuicr launch log:\n%s", session.text())

	// The picker reloads after tuicr, so quitting now exits the loop.
	session.waitFor(t, "Timber review:")
	session.send(t, "q")
	out := session.waitExit(t)
	assert.Contains(t, out, "Review cancelled")
}
