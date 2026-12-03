package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForeachRunsAndSignalsJobsInRex(t *testing.T) {
	t.Parallel()
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Skip("Rex CLI is unavailable")
	}

	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")
	binDir := buildTestTimberBinary(t)
	binary := filepath.Join(binDir, "timber")
	// Record the received prompt and wait for an OS signal without contacting
	// an agent service.
	const agent = `#!/bin/sh
test "$#" -eq 2 && test "$1" = -- || exit 8
printf '%s' "$2" > prompt
trap 'echo TERM > terminated; exit 42' TERM
: > ready
while :; do sleep 1; done
`
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "codex"), []byte(agent), 0o755))
	environment := repository.runtime.Environment
	for _, value := range environment {
		if path, ok := strings.CutPrefix(value, "PATH="); ok {
			environment = shellTestEnvironment(environment, "PATH="+binDir+string(os.PathListSeparator)+path)
			break
		}
	}
	rexCall, environment := isolatedRexServer(t, rex, environment)

	run := func(args ...string) *exec.Cmd {
		t.Helper()
		command := exec.CommandContext(t.Context(), binary, args...)
		command.Env = environment
		command.Dir = repository.home
		// Keep a controlling terminal even though os/exec supplies /dev/null
		// for stdin. Redirected input must still use the text monitor.
		master, slave, err := pty.Open()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = master.Close()
			_ = slave.Close()
		})
		command.ExtraFiles = []*os.File{slave}
		command.SysProcAttr = new(syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 3})
		return command
	}
	paths := []string{repository.worktreePath("wave"), filepath.Join(repository.worktreeRoot, "other", "wave", "other")}

	// One failing job must leave the other job running and preserve its exit status.
	const argument = "spaces; $literal"
	output, err := run("foreach", "wave@repo", "--repo", "other", "--orchestrator", "rex", "--", "sh", "-c",
		`printf '%s\n' "$1" > result; if [ "${PWD##*/}" = other ]; then exit 7; fi`, "job", argument).CombinedOutput()
	require.ErrorAs(t, err, new(*exec.ExitError), string(output))
	sessions, err := rexCall(t.Context(), "ls", "--quiet", "--short=false")
	require.NoError(t, err, string(sessions))
	ids := strings.Fields(string(sessions))
	require.Len(t, ids, 1)
	session := ids[0]
	assert.NotContains(t, string(output), session)
	assert.Contains(t, string(output), "Error Details")
	assert.Regexp(t, `│ repo +│ done +│ none +│`, ansi.Strip(string(output)))
	assert.Contains(t, string(output), "1 of 2 batch jobs failed")
	assert.Contains(t, string(output), "exit status 7")
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "result"))
		require.NoError(t, err)
		assert.Equal(t, argument+"\n", string(got))
	}
	windows, err := rexCall(t.Context(), "window", "ls", "-s", session, "--json")
	require.NoError(t, err, string(windows))
	var layout struct {
		Windows []struct {
			Label string `json:"label"`
		} `json:"windows"`
	}
	require.NoError(t, json.Unmarshal(windows, &layout))
	require.Len(t, layout.Windows, 2)
	assert.ElementsMatch(t, []string{"repo", "other"}, []string{layout.Windows[0].Label, layout.Windows[1].Label})

	var monitorOutput bytes.Buffer
	const prompt = "--literal 'quotes'\nsecond line"
	command := run("foreach", "wave", "--codex="+prompt)
	command.Stdout, command.Stderr = &monitorOutput, &monitorOutput
	require.NoError(t, command.Start())
	t.Cleanup(func() {
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})
	require.Eventually(t, func() bool { return filesExist(paths, "ready") }, 10*time.Second, 25*time.Millisecond)
	require.NoError(t, command.Process.Signal(syscall.SIGTERM))
	require.Error(t, command.Wait(), monitorOutput.String())
	require.Eventually(t, func() bool { return filesExist(paths, "terminated") }, 5*time.Second, 25*time.Millisecond)
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "prompt"))
		require.NoError(t, err)
		assert.Equal(t, prompt, string(got))
	}
}

func filesExist(paths []string, filename string) bool {
	for _, path := range paths {
		if _, err := os.Stat(filepath.Join(path, filename)); err != nil {
			return false
		}
	}
	return true
}

func isolatedRexServer(t *testing.T, rex string, environment []string) (func(context.Context, ...string) ([]byte, error), []string) {
	t.Helper()
	// Unix sockets have a short path limit on macOS and Linux.
	directory, err := os.MkdirTemp("/tmp", "timber-rex-")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(directory)) })
	environment = shellTestEnvironment(environment, "REX_RUNTIME_DIR="+directory, "XDG_STATE_HOME="+directory)
	serverCtx, stop := context.WithCancel(context.WithoutCancel(t.Context()))
	server := exec.CommandContext(serverCtx, rex, "server", "run", "--restore=false", "--state-dir", directory)
	server.Env = environment
	require.NoError(t, server.Start())
	// Stopping the dedicated server also cleans up its sessions.
	t.Cleanup(func() {
		stop()
		_ = server.Wait()
	})

	call := func(ctx context.Context, args ...string) ([]byte, error) {
		command := exec.CommandContext(ctx, rex, append([]string{"--autostart=false"}, args...)...)
		command.Env = environment
		return command.CombinedOutput()
	}
	require.Eventually(t, func() bool {
		result, err := call(t.Context(), "ls", "--json")
		return err == nil && json.Valid(result)
	}, 5*time.Second, 50*time.Millisecond, "Rex test server did not start")
	return call, environment
}
