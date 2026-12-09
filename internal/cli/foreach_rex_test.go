package cli

import (
	"bufio"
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
	"github.com/hinshun/vt10x"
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
	require.NoError(t, os.WriteFile(filepath.Join(repository.home, ".zshrc"), nil, 0o600))
	registerAdditionalRepo(t, repository, "other")
	binDir := buildTestTimberBinary(t)
	binary := filepath.Join(binDir, "timber")
	// Record the received prompt and wait for an OS signal without contacting
	// an agent service.
	const agent = `#!/bin/sh
test "$#" -eq 2 && test "$1" = -- || exit 8
printf '%s' "$2" > prompt
if [ "$2" = "Start over." ]; then exit; fi
trap 'echo TERM > terminated; exit 42' TERM
printf '\033[?2004h'
: > ready
sleep 0.1
printf '\033]7501;id=stub:state=blocked:app=codex:msg=\033\\'
start=$(printf '\033[200~')
end=$(printf '\033[201~')
for destination in follow-up dashboard-prompt; do
    IFS= read -r line
    payload=${line#"$start"}
    while [ "${payload%"$end"}" = "$payload" ]; do
        IFS= read -r line
        payload="$payload
$line"
    done
    printf '\033]7501;id=stub:state=working:app=codex:msg=\033\\'
    printf '%s' "${payload%"$end"}" > "$destination"
    sleep 0.05
    printf '\033]7501;id=stub:state=blocked:app=codex:msg=\033\\'
done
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

	newCommand := func(args ...string) *exec.Cmd {
		command := exec.CommandContext(t.Context(), binary, args...)
		command.Env = environment
		command.Dir = repository.home
		return command
	}
	run := func(args ...string) *exec.Cmd {
		t.Helper()
		command := newCommand(args...)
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
	checkRexShells(t, rexCall, session, paths, "shell-directory")
	tabs := rexTabIDs(t, rexCall, session)
	writeShellDraft(t, rexCall, session)
	repeatOutput, err := run("foreach", "wave", "--", "sh", "-c", "exit 9").CombinedOutput()
	require.ErrorAs(t, err, new(*exec.ExitError), string(repeatOutput))
	assert.Contains(t, string(repeatOutput), "exit status 9")
	assert.Equal(t, tabs, rexTabIDs(t, rexCall, session))
	submitShellDraft(t, rexCall, session, paths[0])
	checkCommandDashboard(t, newCommand("foreach", "wave", "--", "true"), paths)
	transcript, err := rexCall(t.Context(), "capture", "-s", session, "-w", "other", "--trim", "--unwrap")
	require.NoError(t, err, string(transcript))
	assert.Equal(t, 1, strings.Count(string(transcript), "touch dashboard-command"), string(transcript))
	assert.Equal(t, tabs, rexTabIDs(t, rexCall, session))
	checkRexShells(t, rexCall, session, paths, "shell-directory-after")
	sessions, err = rexCall(t.Context(), "ls", "--quiet", "--short=false")
	require.NoError(t, err, string(sessions))
	require.Equal(t, []string{session}, strings.Fields(string(sessions)))
	redirected, err := run("foreach", "wave").CombinedOutput()
	require.ErrorAs(t, err, new(*exec.ExitError), string(redirected))
	assert.Contains(t, string(redirected), "dashboard requires a terminal")

	const prompt = "--literal 'quotes'\nsecond line"
	command := newCommand("foreach", "wave")
	dashboard := startForeachDashboard(t, command)
	require.Eventually(t, func() bool {
		return strings.Contains(dashboard.screen.String(), "Prompt or !command")
	}, 10*time.Second, 25*time.Millisecond)
	assert.Equal(t, tabs, rexTabIDs(t, rexCall, session))
	startAgentFromDashboard(t, dashboard, prompt)
	require.Eventually(t, func() bool { return filesExist(paths, "ready") }, 10*time.Second, 25*time.Millisecond)
	const followUp = "Review the first result.\nThen explain 'the difference'."
	followUpOutput, err := run("foreach", "wave", "--codex="+followUp).CombinedOutput()
	require.NoError(t, err, string(followUpOutput))
	assert.Regexp(t, `│ repo +│ blocked +│ none +│`, ansi.Strip(string(followUpOutput)))
	require.Eventually(t, func() bool { return filesExist(paths, "follow-up") }, 5*time.Second, 25*time.Millisecond)
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "follow-up"))
		require.NoError(t, err)
		assert.Equal(t, followUp, string(got))
	}
	sessions, err = rexCall(t.Context(), "ls", "--quiet", "--short=false")
	require.NoError(t, err, string(sessions))
	require.Equal(t, []string{session}, strings.Fields(string(sessions)))
	pairedTabs := rexTabIDs(t, rexCall, session)
	require.Len(t, pairedTabs, 4)
	for block, tab := range tabs {
		assert.Equal(t, tab, pairedTabs[block])
	}
	checkSplitLayout(t, rexCall, session)
	require.Eventually(t, func() bool {
		return strings.Contains(dashboard.screen.String(), "Prompt for codex")
	}, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "!sh -c 'exit 6'\r")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.Regexp(collect, `│ repo +│ blocked +│ error +│ exit status 6 +│`, dashboard.screen.String())
	}, 10*time.Second, 25*time.Millisecond)

	checkAgentDashboard(t, dashboard, paths)
	require.NoError(t, command.Process.Signal(syscall.SIGTERM))
	require.Error(t, dashboard.waitExit(t))
	require.Eventually(t, func() bool { return filesExist(paths, "terminated") }, 5*time.Second, 25*time.Millisecond)
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "prompt"))
		require.NoError(t, err)
		assert.Equal(t, prompt, string(got))
	}

	restartOutput, err := run("foreach", "wave", "--codex=Start over.").CombinedOutput()
	require.NoError(t, err, string(restartOutput))
	assert.Equal(t, pairedTabs, rexTabIDs(t, rexCall, session))
	for _, path := range paths {
		got, err := os.ReadFile(filepath.Join(path, "prompt"))
		require.NoError(t, err)
		assert.Equal(t, "Start over.", string(got))
	}
	checkFreshCommandDashboard(t, newCommand("foreach", "fresh@repo", "--repo", "other"), rexCall)
}

func checkFreshCommandDashboard(t *testing.T, command *exec.Cmd, rexCall func(context.Context, ...string) ([]byte, error)) {
	t.Helper()
	dashboard := startForeachDashboard(t, command)
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), "Prompt or !command") }, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "!hostname\r")
	host, err := os.Hostname()
	require.NoError(t, err)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		capture, err := rexCall(t.Context(), "capture", "-s", "timber foreach fresh (batch)", "-w", "repo", "--trim")
		if assert.NoError(collect, err) {
			assert.Contains(collect, string(capture), "hostname\n"+host+"\n")
		}
	}, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))
}

func writeShellDraft(t *testing.T, rexCall func(context.Context, ...string) ([]byte, error), session string) {
	t.Helper()
	const command = "printf '%s' 'original input' > shell-draft"
	output, err := rexCall(t.Context(), "send", "-s", session, "-w", "repo", command)
	require.NoError(t, err, string(output))
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		capture, err := rexCall(t.Context(), "capture", "-s", session, "-w", "repo", "--trim")
		if assert.NoError(collect, err) {
			assert.Contains(collect, string(capture), command)
		}
	}, 5*time.Second, 25*time.Millisecond)
}

func submitShellDraft(t *testing.T, rexCall func(context.Context, ...string) ([]byte, error), session, worktree string) {
	t.Helper()
	file := filepath.Join(worktree, "shell-draft")
	require.NoFileExists(t, file)
	output, err := rexCall(t.Context(), "send-key", "-s", session, "-w", "repo", "enter")
	require.NoError(t, err, string(output))
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		content, err := os.ReadFile(file)
		if assert.NoError(collect, err) {
			assert.Equal(collect, "original input", string(content))
		}
	}, 5*time.Second, 25*time.Millisecond)
}

func checkSplitLayout(t *testing.T, rexCall func(context.Context, ...string) ([]byte, error), session string) {
	t.Helper()
	output, err := rexCall(t.Context(), "window", "ls", "-s", session, "--json")
	require.NoError(t, err, string(output))
	type pane struct {
		ID    string `json:"block_id"`
		Label string `json:"label"`
	}
	var layout struct {
		Windows []struct {
			Layers []struct {
				Blocks []pane `json:"blocks"`
				Layout struct {
					Split struct {
						Direction string `json:"direction"`
						Before    pane   `json:"before"`
						After     pane   `json:"after"`
					} `json:"split"`
				} `json:"layout"`
			} `json:"layers"`
		} `json:"windows"`
	}
	require.NoError(t, json.Unmarshal(output, &layout))
	require.Len(t, layout.Windows, 2)
	for _, window := range layout.Windows {
		require.Len(t, window.Layers, 1)
		layer := window.Layers[0]
		require.Len(t, layer.Blocks, 2)
		labels := make(map[string]string)
		for _, block := range layer.Blocks {
			labels[block.ID] = block.Label
		}
		split := layer.Layout.Split
		assert.Equal(t, "horizontal", split.Direction)
		assert.Equal(t, "Timber agent", labels[split.Before.ID])
		assert.Equal(t, "Timber command", labels[split.After.ID])
	}
}

func rexTabIDs(t *testing.T, rexCall func(context.Context, ...string) ([]byte, error), session string) map[string]string {
	t.Helper()
	output, err := rexCall(t.Context(), "block", "ls", "-s", session, "--json")
	require.NoError(t, err, string(output))
	var layout struct {
		Blocks []struct {
			ID     string `json:"block_id"`
			Window string `json:"window_id"`
		} `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal(output, &layout))
	tabs := make(map[string]string)
	for _, block := range layout.Blocks {
		tabs[block.ID] = block.Window
	}
	return tabs
}

type foreachDashboard struct {
	file   *os.File
	screen vt10x.Terminal
	done   <-chan error
}

func (d foreachDashboard) send(t *testing.T, text string) {
	t.Helper()
	_, err := d.file.WriteString(text)
	require.NoError(t, err)
}

func (d foreachDashboard) waitExit(t *testing.T) error {
	t.Helper()
	select {
	case err := <-d.done:
		return err
	case <-time.After(10 * time.Second):
		require.FailNow(t, "dashboard did not exit", "%s", d.screen.String())
		return nil
	}
}

func startForeachDashboard(t *testing.T, command *exec.Cmd) foreachDashboard {
	t.Helper()
	file, err := pty.StartWithSize(command, new(pty.Winsize{Rows: 35, Cols: 100}))
	require.NoError(t, err)
	done := make(chan error, 1)
	screen := vt10x.New(vt10x.WithSize(100, 35), vt10x.WithWriter(file))
	go func() {
		reader := bufio.NewReader(file)
		for screen.Parse(reader) == nil {
		}
	}()
	go func() { done <- command.Wait() }()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = file.Close()
	})
	return foreachDashboard{file: file, screen: screen, done: done}
}

func checkCommandDashboard(t *testing.T, command *exec.Cmd, paths []string) {
	t.Helper()
	dashboard := startForeachDashboard(t, command)
	require.Eventually(t, func() bool { return strings.Count(dashboard.screen.String(), " done ") == len(paths) }, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\tx\t!touch forbidden\r")
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), "Enable at least one worktree") }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\x15\ta")
	require.Eventually(t, func() bool { return strings.Count(dashboard.screen.String(), "[x]") == len(paths) }, 5*time.Second, 25*time.Millisecond)
	selectOtherWorktree(t, dashboard)
	dashboard.send(t, "\x1b[200~!export TIMBER_REX_NATIVE=keyboard; touch dashboard-commanX\x1b[201~")
	dashboard.send(t, "\x1b")
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), "NORMAL") }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "$xad\r")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.True(collect, filesExist(paths[1:], "dashboard-command"), dashboard.screen.String())
	}, 5*time.Second, 25*time.Millisecond)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		screen := dashboard.screen.String()
		assert.Contains(collect, screen, "Prompt")
		assert.Equal(collect, len(paths), strings.Count(screen, " done "), screen)
	}, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\x1b[200~!printf %s \"$TIMBER_REX_NATIVE\" > dashboard-environment\x1b[201~\r")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		content, err := os.ReadFile(filepath.Join(paths[1], "dashboard-environment"))
		if assert.NoError(collect, err) {
			assert.Equal(collect, "keyboard", string(content))
		}
	}, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))
	assert.NoFileExists(t, filepath.Join(paths[0], "dashboard-command"))
	for _, path := range paths {
		assert.NoFileExists(t, filepath.Join(path, "forbidden"))
	}
}

func checkAgentDashboard(t *testing.T, dashboard foreachDashboard, paths []string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), "Prompt for codex") }, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\t")
	selectOtherWorktree(t, dashboard)
	const followUp = "Read the command results.\nExplain what changed."
	dashboard.send(t, "\x1b[200~"+followUp+"\x1b[201~\r")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		got, err := os.ReadFile(filepath.Join(paths[1], "dashboard-prompt"))
		if assert.NoError(collect, err) {
			assert.Equal(collect, followUp, string(got))
		}
	}, 5*time.Second, 25*time.Millisecond)
	assert.NoFileExists(t, filepath.Join(paths[0], "dashboard-prompt"))
}

func selectOtherWorktree(t *testing.T, dashboard foreachDashboard) {
	t.Helper()
	dashboard.send(t, "x")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.Regexp(collect, `> \[ \] +│ other`, dashboard.screen.String())
	}, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, " \t")
}

func startAgentFromDashboard(t *testing.T, dashboard foreachDashboard, prompt string) {
	t.Helper()
	dashboard.send(t, "\x1b[200~"+prompt+"\x1b[201~\r")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.Regexp(collect, `(?m)^› antigravity *\n  claude`, dashboard.screen.String())
	}, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\x1b[B")
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), "› claude") }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "zzzzz\r")
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), "No matching agents") }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\x1b")
	require.Eventually(t, func() bool { return strings.Contains(dashboard.screen.String(), strings.Split(prompt, "\n")[0]) }, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\rCoD")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		screen := dashboard.screen.String()
		assert.Contains(collect, screen, "› codex")
		assert.NotContains(collect, screen, "claude")
	}, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\r")
}

func checkRexShells(t *testing.T, rexCall func(context.Context, ...string) ([]byte, error), session string, paths []string, filename string) {
	t.Helper()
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
	for _, window := range layout.Windows {
		shellInput, err := rexCall(t.Context(), "send", "-s", session, "-w", window.Label, "pwd > "+filename)
		require.NoError(t, err, string(shellInput))
		enter, err := rexCall(t.Context(), "send-key", "-s", session, "-w", window.Label, "enter")
		require.NoError(t, err, string(enter))
	}
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		for _, path := range paths {
			got, err := os.ReadFile(filepath.Join(path, filename))
			if assert.NoError(collect, err) {
				assert.Equal(collect, path+"\n", string(got))
			}
		}
	}, 5*time.Second, 25*time.Millisecond)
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
	server.Cancel = func() error {
		return server.Process.Signal(syscall.SIGTERM)
	}
	server.WaitDelay = 5 * time.Second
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

func TestForeachThrottlesParallelJobsInRex(t *testing.T) {
	t.Parallel()
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Skip("Rex CLI is unavailable")
	}

	repository := newTestRepository(t)
	require.NoError(t, os.WriteFile(filepath.Join(repository.home, ".zshrc"), nil, 0o600))
	for _, name := range []string{"two", "three", "four"} {
		registerAdditionalRepo(t, repository, name)
	}
	binDir := buildTestTimberBinary(t)
	binary := filepath.Join(binDir, "timber")

	const measureScript = `#!/bin/sh
dir=$1
done_file=$2
slot="$dir/active.$$"
: > "$slot"
set -- "$dir"/active.*
: > "$dir/peak.$#"
i=0
while [ "$i" -lt 100 ]; do
    [ -f "$dir/peak.2" ] && break
    set -- "$dir"/active.*
    : > "$dir/peak.$#"
    sleep 0.02
    i=$((i + 1))
done
sleep 0.2
set -- "$dir"/active.*
: > "$dir/peak.$#"
rm -f "$slot"
: > "$done_file"
`
	measurePath := filepath.Join(binDir, "measure-slot")
	require.NoError(t, os.WriteFile(measurePath, []byte(measureScript), 0o755))

	const agentScript = `#!/bin/sh
test "$#" -eq 2 && test "$1" = -- || exit 8
state_dir=$(cat "$TIMBER_TEST_AGENT_STATE")
printf '\033[?2004h'
printf '\033]7501;id=stub:state=working:app=codex:msg=\033\\'
measure-slot "$state_dir" agent-init
if [ "${PWD##*/}" = repo ]; then
    printf '\033]7501;id=stub:state=blocked:app=codex:msg=\033\\'
else
    printf '\033]7501;id=stub:state=idle:app=codex:msg=\033\\'
fi
start=$(printf '\033[200~')
end=$(printf '\033[201~')
IFS= read -r line
payload=${line#"$start"}
while [ "${payload%"$end"}" = "$payload" ]; do
    IFS= read -r line
    payload="$payload
$line"
done
state_dir=$(cat "$TIMBER_TEST_AGENT_STATE")
printf '\033]7501;id=stub:state=working:app=codex:msg=\033\\'
measure-slot "$state_dir" agent-followup
printf '\033]7501;id=stub:state=idle:app=codex:msg=\033\\'
while :; do sleep 1; done
`
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "codex"), []byte(agentScript), 0o755))

	agentStatePointer := filepath.Join(t.TempDir(), "agent-state-dir")
	environment := repository.runtime.Environment
	for _, value := range environment {
		if path, ok := strings.CutPrefix(value, "PATH="); ok {
			environment = shellTestEnvironment(environment,
				"PATH="+binDir+string(os.PathListSeparator)+path,
				"TIMBER_TEST_AGENT_STATE="+agentStatePointer,
			)
			break
		}
	}
	_, environment = isolatedRexServer(t, rex, environment)

	newCommand := func(args ...string) *exec.Cmd {
		command := exec.CommandContext(t.Context(), binary, args...)
		command.Env = environment
		command.Dir = repository.home
		return command
	}
	paths := []string{
		repository.worktreePath("throttled"),
		filepath.Join(repository.worktreeRoot, "two", "throttled", "two"),
		filepath.Join(repository.worktreeRoot, "three", "throttled", "three"),
		filepath.Join(repository.worktreeRoot, "four", "throttled", "four"),
	}

	// 1. CLI commands run in parallel and respect --jobs 2.
	cmdState := t.TempDir()
	output, err := newCommand("foreach", "throttled@repo",
		"--repo", "two", "--repo", "three", "--repo", "four",
		"--orchestrator", "rex", "--jobs", "2",
		"--", "measure-slot", cmdState, "cmd-done").CombinedOutput()
	require.NoError(t, err, string(output))
	require.True(t, filesExist(paths, "cmd-done"))
	assertPeakTwo(t, cmdState)

	// 2. Dashboard !commands run in parallel and respect --jobs 2.
	shellState := t.TempDir()
	dashboard := startForeachDashboard(t, newCommand("foreach", "throttled", "--orchestrator", "rex", "--jobs", "2"))
	require.Eventually(t, func() bool {
		return strings.Contains(dashboard.screen.String(), "Prompt or !command")
	}, 10*time.Second, 25*time.Millisecond)
	dashboard.send(t, "!measure-slot "+shellState+" shell-done\r")
	require.Eventually(t, func() bool { return filesExist(paths, "shell-done") }, 15*time.Second, 25*time.Millisecond)
	assertPeakTwo(t, shellState)
	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))

	// 3. Initial agent prompts run in parallel and throttle via OSC 7501 (idle and blocked release slots).
	agentInitState := t.TempDir()
	require.NoError(t, os.WriteFile(agentStatePointer, []byte(agentInitState), 0o600))
	agentOutput, err := newCommand("foreach", "throttled", "--orchestrator", "rex", "--jobs", "2", "--codex", "Initial task").CombinedOutput()
	require.NoError(t, err, string(agentOutput))
	require.True(t, filesExist(paths, "agent-init"))
	assertPeakTwo(t, agentInitState)
	assert.Regexp(t, `│ repo +│ blocked +│ none +│`, ansi.Strip(string(agentOutput)))

	// 4. Follow-up prompts to live agents also run in parallel and throttle via OSC 7501.
	agentFollowUpState := t.TempDir()
	require.NoError(t, os.WriteFile(agentStatePointer, []byte(agentFollowUpState), 0o600))
	followUpOutput, err := newCommand("foreach", "throttled", "--orchestrator", "rex", "--jobs", "2", "--codex", "Follow-up task").CombinedOutput()
	require.NoError(t, err, string(followUpOutput))
	require.True(t, filesExist(paths, "agent-followup"))
	assertPeakTwo(t, agentFollowUpState)
}

func assertPeakTwo(t *testing.T, stateDir string) {
	t.Helper()
	assert.FileExists(t, filepath.Join(stateDir, "peak.2"))
	assert.NoFileExists(t, filepath.Join(stateDir, "peak.3"))
	assert.NoFileExists(t, filepath.Join(stateDir, "peak.4"))
}

func TestForeachRexDashboardAvoidsSteadyStateBlockCallPolling(t *testing.T) {
	t.Parallel()
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Skip("Rex CLI is unavailable")
	}

	repository := newTestRepository(t)
	require.NoError(t, os.WriteFile(filepath.Join(repository.home, ".zshrc"), nil, 0o600))
	registerAdditionalRepo(t, repository, "other")
	binDir := buildTestTimberBinary(t)
	binary := filepath.Join(binDir, "timber")

	logPath := filepath.Join(t.TempDir(), "rex-calls.log")
	wrapper := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$TIMBER_TEST_REX_LOG\"\nexec \"" + rex + "\" \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "rex"), []byte(wrapper), 0o755))

	environment := repository.runtime.Environment
	for _, value := range environment {
		if path, ok := strings.CutPrefix(value, "PATH="); ok {
			environment = shellTestEnvironment(environment,
				"PATH="+binDir+string(os.PathListSeparator)+path,
				"TIMBER_TEST_REX_LOG="+logPath,
			)
			break
		}
	}
	_, environment = isolatedRexServer(t, rex, environment)

	newCommand := func(args ...string) *exec.Cmd {
		command := exec.CommandContext(t.Context(), binary, args...)
		command.Env = environment
		command.Dir = repository.home
		return command
	}

	output, err := newCommand("foreach", "quiet@repo", "--repo", "other", "--orchestrator", "rex", "--", "true").CombinedOutput()
	require.NoError(t, err, string(output))

	dashboard := startForeachDashboard(t, newCommand("foreach", "quiet", "--orchestrator", "rex"))
	require.Eventually(t, func() bool {
		screen := ansi.Strip(dashboard.screen.String())
		return strings.Contains(screen, "repo") && strings.Contains(screen, "done")
	}, 10*time.Second, 25*time.Millisecond)

	// Clear setup calls and observe the idle dashboard for over two legacy poll intervals.
	require.NoError(t, os.WriteFile(logPath, nil, 0o600))
	time.Sleep(2500 * time.Millisecond)

	logged, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(string(logged)), "idle Rex dashboard must not spawn rex polling subprocesses")

	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))
}
