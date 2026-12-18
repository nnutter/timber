package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestForeachHerdrDesktopUsesCoreWorkers(t *testing.T) {
	t.Parallel()
	core, err := exec.LookPath("herdr-core")
	if err != nil {
		t.Skip("Herdr Core is unavailable")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python is unavailable for the Desktop layout fixture")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("Zsh is unavailable")
	}
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")
	require.NoError(t, os.WriteFile(filepath.Join(repository.home, ".zshrc"), nil, 0o600))
	bin := buildTestTimberBinary(t)
	directory, err := os.MkdirTemp("/tmp", "timber-core-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(directory) })

	// Implement the Desktop layout API at the process boundary. Terminal
	// creation and input go through the installed Core and real PTYs.
	const layout = `
import fcntl, json, os, subprocess, sys
from pathlib import Path

path = Path(os.environ["TIMBER_TEST_DESKTOP_LAYOUT"])
lock = open(str(path) + ".lock", "w")
fcntl.flock(lock, fcntl.LOCK_EX)
spaces = json.loads(path.read_text()) if path.exists() else []
match sys.argv[1:]:
    case ["status"]:
        print("{}")
    case ["ls"]:
        print(json.dumps({"spaces": spaces}))
    case ["do", action, payload]:
        options = json.loads(payload)
        if action == "space.new":
            assert options["focus"] is False and options["machine"] == ""
            space = {"id": "space", "name": options["name"], "tabs": []}
            spaces.append(space)
        elif action == "tab.new":
            assert options["focus"] is False
            space = next(s for s in spaces if s["id"] == options["space"])
        else:
            space, = spaces
            tab = next(t for t in space["tabs"] if any(p["pane"] == options["pane"] for p in t["terminals"]))
        if action == "pane.swap":
            panes = tab["terminals"]
            assert len(panes) == 2
            assert panes[0]["pane"] == options["target"]
            assert panes[1]["pane"] == options["pane"]
            panes.reverse()
            result = {}
        else:
            cwd = tab["folder"] if action == "pane.split" else options["folder"]
            argv = options["argv"]
            if action != "pane.split":
                shell = os.environ["SHELL"]
                argv = [shell, "-ic", '"$@"; exec "$0" -i', shell, *argv]
            terminal = json.loads(subprocess.check_output([
                os.environ["TIMBER_TEST_CORE"], "run", "--json", "--bg",
                "--outlive-parent", "--cwd", cwd, "--", *argv
            ]))["address"]
            pane = {"terminal": terminal, "pane": "pane-" + terminal}
            if action != "pane.split":
                tab = {"id": "tab-" + terminal, "name": options.get("tab", options["name"]),
                       "folder": cwd, "terminals": []}
                space["tabs"].append(tab)
            tab["terminals"].append(pane)
            result = {"space": space["id"], "tab": tab["id"], **pane}
        path.write_text(json.dumps(spaces))
        print(json.dumps(result))
    case _:
        raise RuntimeError(sys.argv)
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "herdr-app"), []byte("#!"+python+"\n"+layout), 0o700))
	const agent = `#!/bin/sh
test "$#" -eq 2 && test "$1" = -- || exit 8
if [ "${PWD##*/}" = other ]; then
    printf '\033]7501;state=idle:app=codex\033\\'
fi
printf '%s' "$2" > desktop-initial-prompt
IFS= read -r line
printf '%s' "$line" > desktop-follow-up
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "codex"), []byte(agent), 0o700))
	environment := repository.runtime.Environment
	for _, entry := range environment {
		if path, ok := strings.CutPrefix(entry, "PATH="); ok {
			testPath := strings.Join([]string{bin, filepath.Dir(core), path}, string(os.PathListSeparator))
			environment = shellTestEnvironment(environment, "PATH="+testPath)
			break
		}
	}
	environment = shellTestEnvironment(environment,
		"HC_RUNTIME="+directory, "HC_SOCKET="+filepath.Join(directory, "core.sock"),
		"XDG_CONFIG_HOME="+directory, "XDG_STATE_HOME="+directory, "XDG_RUNTIME_DIR="+directory,
		"SHELL="+zsh, "TIMBER_TEST_CORE="+core, "TIMBER_TEST_DESKTOP_LAYOUT="+filepath.Join(directory, "layout.json"))
	t.Cleanup(func() {
		stop := exec.Command(core, "server", "stop")
		stop.Env = environment
		_ = stop.Run()
	})
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "timber"), args...)
		cmd.Dir, cmd.Env = repository.home, environment
		return cmd
	}
	output, err := command("foreach", "wave@repo", "--repo", "other", "--orchestrator", "herdr", "--", "sh", "-c", "touch initial").CombinedOutput()
	require.NoError(t, err, string(output))
	paths := []string{repository.worktreePath("wave"), filepath.Join(repository.worktreeRoot, "other", "wave", "other")}
	require.True(t, filesExist(paths, "initial"))
	before, err := os.ReadFile(filepath.Join(directory, "layout.json"))
	require.NoError(t, err)

	output, err = command("foreach", "wave", "--orchestrator", "herdr", "--", "true").CombinedOutput()
	require.NoError(t, err, string(output))
	checkCommandDashboard(t, command("foreach", "wave", "--orchestrator", "herdr"), paths)
	after, err := os.ReadFile(filepath.Join(directory, "layout.json"))
	require.NoError(t, err)
	require.Equal(t, before, after, "subsequent commands should keep the existing tabs")

	dashboard := startForeachDashboard(t, command("foreach", "wave", "--orchestrator", "herdr", "--codex", "Begin."))
	require.Eventually(t, func() bool { return filesExist(paths, "desktop-initial-prompt") }, 5*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool {
		screen := dashboard.screen.String()
		return strings.Contains(screen, " idle ") && strings.Contains(screen, " running ")
	}, 5*time.Second, 25*time.Millisecond)
	dashboard.send(t, "\tq")
	require.NoError(t, dashboard.waitExit(t))

	output, err = command("foreach", "wave", "--orchestrator", "herdr", "--codex", "/clear").CombinedOutput()
	require.NoError(t, err, string(output))
	require.Eventually(t, func() bool { return filesExist(paths, "desktop-follow-up") }, 5*time.Second, 25*time.Millisecond)
	for _, path := range paths {
		prompt, err := os.ReadFile(filepath.Join(path, "desktop-follow-up"))
		require.NoError(t, err)
		require.Equal(t, "/clear", string(prompt))
	}
}
