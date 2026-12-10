package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func installFakeStackGh(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := resolvedTempDir(t)
	logPath := filepath.Join(dir, "gh.log")
	scriptPath := filepath.Join(dir, "gh")
	script := "#!/usr/bin/env sh\nset -eu\nprintf '%s\\n' \"$*\" >> \"" + logPath + "\"\n" + body + "\n"
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o700))
	return scriptPath, logPath
}

func readFakeStackGhLog(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func TestStackInitCommand(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghPath, logPath := installFakeStackGh(t, "exit 0")
	env.runtime.GhExecutable = ghPath

	result := env.runTimber(t, "stack", "init", at(testRepoName, "part-1"), "part-2")
	require.NoError(t, result.err, result.stderr)

	expectedTop := env.worktreePath("part-2")
	assert.Equal(t, expectedTop, strings.TrimSpace(result.stdout))
	assert.Equal(t, []string{"stack init --base main part-1 part-2"}, readFakeStackGhLog(t, logPath))
}

func TestStackAddCommand(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	createResult := env.runTimber(t, "create", at(testRepoName, "part-1"))
	require.NoError(t, createResult.err, createResult.stderr)

	ghPath, logPath := installFakeStackGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-1","branches":[{"name":"part-1","isCurrent":true}]}'
  exit 0
fi
exit 0
`)
	env.runtime.CurrentDirectory = env.worktreePath("part-1")
	env.runtime.GhExecutable = ghPath

	result := env.runTimber(t, "stack", "add", "part-2")
	require.NoError(t, result.err, result.stderr)

	assert.Equal(t, env.worktreePath("part-2"), strings.TrimSpace(result.stdout))
	assert.Equal(t, []string{
		"stack view --json",
		"stack add part-2",
	}, readFakeStackGhLog(t, logPath))
}

func TestStackPushAndSubmitCommands(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	createResult := env.runTimber(t, "create", at(testRepoName, "part-1"))
	require.NoError(t, createResult.err, createResult.stderr)

	ghPath, logPath := installFakeStackGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-1","branches":[{"name":"part-1","isCurrent":true}]}'
  exit 0
fi
exit 0
`)
	env.runtime.CurrentDirectory = env.worktreePath("part-1")
	env.runtime.GhExecutable = ghPath

	pushResult := env.runTimber(t, "stack", "push", "--no-atomic")
	require.NoError(t, pushResult.err, pushResult.stderr)

	submitResult := env.runTimber(t, "stack", "submit", "--auto", "--open")
	require.NoError(t, submitResult.err, submitResult.stderr)

	assert.Equal(t, []string{
		"stack push --no-atomic",
		"stack view --json",
		"stack submit --auto --open",
	}, readFakeStackGhLog(t, logPath))
}

func TestStackRebaseCommand(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeStackGh(t, "exit 0")
	env.runtime.GhExecutable = ghInit

	initResult := env.runTimber(t, "stack", "init", at(testRepoName, "part-1"), "part-2")
	require.NoError(t, initResult.err, initResult.stderr)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	runGitCommand(t, part1Path, "config", "user.name", "Test User")
	runGitCommand(t, part1Path, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(part1Path, "p1.txt"), []byte("1\n"), 0o644))
	runGitCommand(t, part1Path, "add", "p1.txt")
	runGitCommand(t, part1Path, "commit", "-m", "part 1")
	require.NoError(t, os.WriteFile(filepath.Join(part2Path, "p2.txt"), []byte("2\n"), 0o644))
	runGitCommand(t, part2Path, "add", "p2.txt")
	runGitCommand(t, part2Path, "commit", "-m", "part 2")

	ghView, _ := installFakeStackGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-1","branches":[{"name":"part-1","isCurrent":true},{"name":"part-2"}]}'
  exit 0
fi
exit 0
`)
	env.runtime.CurrentDirectory = part1Path
	env.runtime.GhExecutable = ghView

	rebaseResult := env.runTimber(t, "stack", "rebase", "--no-trunk")
	require.NoError(t, rebaseResult.err, rebaseResult.stderr)
	assert.FileExists(t, filepath.Join(part2Path, "p1.txt"))
}

func TestStackViewCommandRendersTable(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	createResult := env.runTimber(t, "create", at(testRepoName, "part-1"))
	require.NoError(t, createResult.err, createResult.stderr)

	ghView, _ := installFakeStackGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-2","branches":[{"name":"part-1","head":"1111111aaaa","isMerged":true,"pr":{"number":10,"state":"MERGED"}},{"name":"part-2","head":"2222222bbbb","isCurrent":true,"needsRebase":true,"pr":{"number":11,"state":"OPEN"}}]}'
  exit 0
fi
exit 0
`)
	env.runtime.CurrentDirectory = env.worktreePath("part-1")
	env.runtime.GhExecutable = ghView

	result := env.runTimber(t, "stack", "view")
	require.NoError(t, result.err, result.stderr)

	output := result.stdout
	assert.Contains(t, output, "Branch")
	assert.Contains(t, output, "Base")
	assert.Contains(t, output, "Head")
	assert.Contains(t, output, "Status")
	assert.Contains(t, output, "PR")
	assert.Contains(t, output, "  part-1")
	assert.Contains(t, output, "main")
	assert.Contains(t, output, "1111111")
	assert.Contains(t, output, "merged")
	assert.Contains(t, output, "#10 (MERGED)")
	assert.Contains(t, output, "* part-2")
	assert.Contains(t, output, "2222222")
	assert.Contains(t, output, "needs rebase")
	assert.Contains(t, output, "#11 (OPEN)")
}

func TestStackRemoveCommand(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeStackGh(t, "exit 0")
	env.runtime.GhExecutable = ghInit

	initResult := env.runTimber(t, "stack", "init", at(testRepoName, "part-1"), "part-2")
	require.NoError(t, initResult.err, initResult.stderr)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")

	ghView, logPath := installFakeStackGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-2","branches":[{"name":"part-1"},{"name":"part-2","isCurrent":true}]}'
  exit 0
fi
exit 0
`)
	env.runtime.CurrentDirectory = part2Path
	env.runtime.GhExecutable = ghView

	removeResult := env.runTimber(t, "stack", "rm")
	require.NoError(t, removeResult.err, removeResult.stderr)
	assert.NoDirExists(t, part2Path)
	assert.DirExists(t, part1Path)
	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
		"stack init --base main part-1",
	}, readFakeStackGhLog(t, logPath))
}

func TestStackPruneCommand(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeStackGh(t, "exit 0")
	env.runtime.GhExecutable = ghInit

	initResult := env.runTimber(t, "stack", "init", at(testRepoName, "part-1"), "part-2")
	require.NoError(t, initResult.err, initResult.stderr)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	runGitCommand(t, part1Path, "config", "user.name", "Test User")
	runGitCommand(t, part1Path, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(part1Path, "p1.txt"), []byte("1\n"), 0o644))
	runGitCommand(t, part1Path, "add", "p1.txt")
	runGitCommand(t, part1Path, "commit", "-m", "squash-merged 1")
	require.NoError(t, os.WriteFile(filepath.Join(part2Path, "p2.txt"), []byte("2\n"), 0o644))
	runGitCommand(t, part2Path, "add", "p2.txt")
	runGitCommand(t, part2Path, "commit", "-m", "squash-merged 2")

	ghView, logPath := installFakeStackGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-2","branches":[{"name":"part-1","isMerged":true},{"name":"part-2","isCurrent":true,"isMerged":true}]}'
  exit 0
fi
exit 0
`)
	env.runtime.CurrentDirectory = part2Path
	env.runtime.GhExecutable = ghView

	dryRunResult := env.runTimber(t, "stack", "prune", "--dry-run")
	require.NoError(t, dryRunResult.err, dryRunResult.stderr)
	assert.Contains(t, dryRunResult.stderr, "would prune part-1 ("+testRepoName+")")
	assert.Contains(t, dryRunResult.stderr, "would prune part-2 ("+testRepoName+")")
	assert.DirExists(t, part1Path)
	assert.DirExists(t, part2Path)

	pruneResult := env.runTimber(t, "stack", "clean")
	require.NoError(t, pruneResult.err, pruneResult.stderr)
	assert.Contains(t, pruneResult.stderr, "removed part-1")
	assert.Contains(t, pruneResult.stderr, "removed part-2")
	assert.Contains(t, pruneResult.stderr, "current directory was removed")
	assert.NoDirExists(t, part1Path)
	assert.NoDirExists(t, part2Path)
	assert.Equal(t, []string{
		"stack view --json",
		"stack view --json",
		"stack unstack --local",
	}, readFakeStackGhLog(t, logPath))
}
