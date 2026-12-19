package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForeachReusesHerdrPanes(t *testing.T) {
	t.Parallel()
	herdr, err := exec.LookPath("herdr")
	if err != nil {
		t.Skip("Herdr CLI is unavailable")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("Zsh is unavailable")
	}
	repository := newTestRepository(t)
	require.NoError(t, os.WriteFile(filepath.Join(repository.home, ".zshrc"), nil, 0o600))
	registerAdditionalRepo(t, repository, "other")
	bin := buildTestTimberBinary(t)
	binary := filepath.Join(bin, "timber")
	// Report a live agent through Herdr without launching an agent service.
	const agent = `#!/bin/sh
test "$#" -eq 2 && test "$1" = -- || exit 8
printf '%s' "$2" > initial-prompt
if [ "$2" = "Finish." ]; then exit; fi
herdr pane report-agent "$HERDR_PANE_ID" --source timber-test --agent codex --state idle
printf '\033[?2004h'
: > agent-ready
IFS= read -r line
start=$(printf '\033[200~')
end=$(printf '\033[201~')
payload=${line#"$start"}
while [ "${payload%"$end"}" = "$payload" ]; do
	IFS= read -r line || exit 8
	payload="$payload
$line"
done
printf '%s' "${payload%"$end"}" > follow-up
printf '\033[?2004l'
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "codex"), []byte(agent), 0o700))
	environment := repository.runtime.Environment
	for _, entry := range environment {
		if path, ok := strings.CutPrefix(entry, "PATH="); ok {
			environment = shellTestEnvironment(environment, "PATH="+bin+string(os.PathListSeparator)+path)
			break
		}
	}
	call, environment := isolatedHerdrServer(t, herdr, zsh, environment)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir, cmd.Env = repository.home, environment
		return cmd
	}
	const argument = "spaces; '$literal'\nsecond line"
	output, err := command("foreach", "wave@repo", "--repo", "other", "--orchestrator", "herdr", "--", "sh", "-c",
		`printf '%s' "$1" > result; if [ "${PWD##*/}" = other ]; then exit 7; fi`, "job", argument).CombinedOutput()
	require.ErrorAs(t, err, new(*exec.ExitError), string(output))
	assert.Contains(t, string(output), "1 of 2 batch jobs failed")
	assert.Contains(t, string(output), "exit status 7")
	paths := []string{repository.worktreePath("wave"), filepath.Join(repository.worktreeRoot, "other", "wave", "other")}
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "result"))
		require.NoError(t, err)
		assert.Equal(t, argument, string(got))
	}

	var workspace struct {
		Result struct {
			Workspaces []struct {
				ID    string `json:"workspace_id"`
				Label string `json:"label"`
			} `json:"workspaces"`
		} `json:"result"`
	}
	output, err = call("workspace", "list")
	require.NoError(t, err, string(output))
	require.NoError(t, json.Unmarshal(output, &workspace))
	require.Len(t, workspace.Result.Workspaces, 1)
	assert.Equal(t, "timber foreach wave (batch)", workspace.Result.Workspaces[0].Label)
	id := workspace.Result.Workspaces[0].ID
	before := herdrPaneIDs(t, call, id)
	require.Len(t, before, 2)

	output, err = command("foreach", "wave", "--orchestrator", "herdr", "--", "true").CombinedOutput()
	require.NoError(t, err, string(output))
	checkCommandDashboard(t, command("foreach", "wave", "--orchestrator", "herdr"), paths)
	assert.ElementsMatch(t, before, herdrPaneIDs(t, call, id))

	dashboard := startForeachDashboard(t, command("foreach", "wave", "--orchestrator", "herdr", "--codex", "Initial prompt."))
	require.Eventually(t, func() bool { return filesExist(paths, "agent-ready") }, 10*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool { return strings.Count(dashboard.screen.String(), " idle ") == len(paths) }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))

	paired := herdrPaneIDs(t, call, id)
	require.Len(t, paired, 4)
	for _, pane := range before {
		var neighbor struct {
			Result struct {
				Neighbor struct {
					ID string `json:"neighbor_pane_id"`
				} `json:"neighbor"`
			} `json:"result"`
		}
		output, err := call("pane", "neighbor", "--pane", pane, "--direction", "left")
		require.NoError(t, err, string(output))
		require.NoError(t, json.Unmarshal(output, &neighbor))
		assert.NotEmpty(t, neighbor.Result.Neighbor.ID)
		assert.Contains(t, paired, neighbor.Result.Neighbor.ID)
		assert.NotContains(t, before, neighbor.Result.Neighbor.ID)
	}
	const followUp = "Read the results.\nDescribe the failure."
	output, err = command("foreach", "wave", "--orchestrator", "herdr", "--codex", followUp).CombinedOutput()
	require.NoError(t, err, string(output))
	require.Eventually(t, func() bool { return filesExist(paths, "follow-up") }, 5*time.Second, 25*time.Millisecond)
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "follow-up"))
		require.NoError(t, err)
		assert.Equal(t, followUp, string(got))
	}

	dashboard = startForeachDashboard(t, command("foreach", "wave", "--orchestrator", "herdr"))
	require.Eventually(t, func() bool { return strings.Count(dashboard.screen.String(), " exited ") == len(paths) }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))
	output, err = command("foreach", "wave", "--orchestrator", "herdr", "--codex", "Finish.").CombinedOutput()
	require.NoError(t, err, string(output))
	assert.ElementsMatch(t, paired, herdrPaneIDs(t, call, id))

	interrupted := command("foreach", "wave", "--orchestrator", "herdr", "--", "sh", "-c",
		`trap 'touch terminated; exit' TERM; touch command-ready; while :; do sleep 1; done`)
	require.NoError(t, interrupted.Start())
	done := make(chan error, 1)
	go func() { done <- interrupted.Wait() }()
	t.Cleanup(func() { _ = interrupted.Process.Kill() })
	require.Eventually(t, func() bool { return filesExist(paths, "command-ready") }, 5*time.Second, 25*time.Millisecond)
	require.NoError(t, interrupted.Process.Signal(syscall.SIGTERM))
	select {
	case err := <-done:
		require.Error(t, err)
	case <-ctx.Done():
		require.FailNow(t, "timber did not exit after SIGTERM")
	}
	require.Eventually(t, func() bool { return filesExist(paths, "terminated") }, 5*time.Second, 25*time.Millisecond)
}

func herdrPaneIDs(t *testing.T, call func(...string) ([]byte, error), workspace string) []string {
	t.Helper()
	output, err := call("pane", "list", "--workspace", workspace)
	require.NoError(t, err, string(output))
	var response struct {
		Result struct {
			Panes []struct {
				ID string `json:"pane_id"`
			} `json:"panes"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(output, &response))
	ids := make([]string, 0, len(response.Result.Panes))
	for _, pane := range response.Result.Panes {
		ids = append(ids, pane.ID)
	}
	return ids
}

func isolatedHerdrServer(t *testing.T, herdr, zsh string, environment []string) (func(...string) ([]byte, error), []string) {
	t.Helper()
	// Unix sockets have a short path limit on macOS and Linux.
	directory, err := os.MkdirTemp("/tmp", "timber-herdr-")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(directory)) })
	environment = shellTestEnvironment(environment, "XDG_CONFIG_HOME="+directory, "XDG_DATA_HOME="+directory, "XDG_STATE_HOME="+directory, "XDG_RUNTIME_DIR="+directory, "SHELL="+zsh)
	ctx, stop := context.WithCancel(context.WithoutCancel(t.Context()))
	server := exec.CommandContext(ctx, herdr, "server")
	server.Env = environment
	server.Cancel = func() error {
		return server.Process.Signal(syscall.SIGTERM)
	}
	server.WaitDelay = 5 * time.Second
	require.NoError(t, server.Start())
	t.Cleanup(func() {
		stop()
		_ = server.Wait()
	})
	call := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), herdr, args...)
		cmd.Env = environment
		return cmd.CombinedOutput()
	}
	require.Eventually(t, func() bool {
		output, err := call("workspace", "list")
		return err == nil && json.Valid(output)
	}, 5*time.Second, 50*time.Millisecond, "Herdr test server did not start")
	return call, environment
}
