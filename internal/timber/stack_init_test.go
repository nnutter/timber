package timber

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// installFakeGh installs a stub gh executable that logs invocations and runs
// the provided shell body.
func installFakeGh(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := resolvedTempDir(t)
	logPath := filepath.Join(dir, "gh.log")
	scriptPath := filepath.Join(dir, "gh")
	script := "#!/usr/bin/env sh\nset -eu\nprintf '%s\\n' \"$*\" >> \"" + logPath + "\"\n" + body + "\n"
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o700))
	return scriptPath, logPath
}

func readFakeGhLog(t *testing.T, logPath string) []string {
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

func TestStackInitCurrentWorktree(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	worktreePath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "feature-one"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, logPath := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.CurrentDirectory = worktreePath
	runtime.GhExecutable = ghPath

	gotPath, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, nil, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)
	assert.Equal(t, worktreePath, gotPath)

	calls := readFakeGhLog(t, logPath)
	require.Len(t, calls, 1)
	assert.Equal(t, "stack init --base main feature-one", calls[0])
}

func TestStackInitCreatesStackedWorktreesWithLocalUpstreams(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghPath, logPath := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghPath

	topPath, err := runtime.StackInit(
		t.Context(),
		&bytes.Buffer{},
		io.Discard,
		[]string{at(testRepoName, "part-1"), "part-2"},
		StackInitOptions{},
		testCreateReporters(),
	)
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	assert.Equal(t, part2Path, topPath)
	assert.DirExists(t, part1Path)
	assert.DirExists(t, part2Path)

	assert.Equal(t, "origin/main", strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "--abbrev-ref", "part-1@{upstream}")))
	assert.Equal(t, ".", strings.TrimSpace(runGitCommand(t, part2Path, "config", "--get", "branch.part-2.remote")))
	assert.Equal(t, "refs/heads/part-1", strings.TrimSpace(runGitCommand(t, part2Path, "config", "--get", "branch.part-2.merge")))
	assert.Equal(t, "part-1", strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "--abbrev-ref", "part-2@{upstream}")))

	calls := readFakeGhLog(t, logPath)
	require.Len(t, calls, 1)
	assert.Equal(t, "stack init --base main part-1 part-2", calls[0])
}

func TestStackInitRollsBackCreatedWorktreesOnGhFailure(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	existingPath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "existing-base"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, _ := installFakeGh(t, "echo 'gh stack failed' >&2; exit 1")
	runtime := env.runtime
	runtime.GhExecutable = ghPath

	_, err = runtime.StackInit(
		t.Context(),
		&bytes.Buffer{},
		io.Discard,
		[]string{at(testRepoName, "existing-base"), "new-child"},
		StackInitOptions{},
		testCreateReporters(),
	)
	require.ErrorContains(t, err, "gh stack failed")

	// Pre-existing worktree stays intact; newly created child is rolled back.
	assert.DirExists(t, existingPath)
	assert.NoDirExists(t, env.worktreePath("new-child"))
}
