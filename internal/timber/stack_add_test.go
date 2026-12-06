package timber

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStackAddToExistingStack(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	parentPath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, logPath := installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-1","branches":[{"name":"part-1","isCurrent":true}]}'
  exit 0
fi
exit 0
`)
	runtime := env.runtime
	runtime.CurrentDirectory = parentPath
	runtime.GhExecutable = ghPath

	childPath, err := runtime.StackAdd(t.Context(), &bytes.Buffer{}, io.Discard, "part-2", testCreateReporters())
	require.NoError(t, err)

	assert.Equal(t, env.worktreePath("part-2"), childPath)
	assert.Equal(t, ".", strings.TrimSpace(runGitCommand(t, childPath, "config", "--get", "branch.part-2.remote")))
	assert.Equal(t, "refs/heads/part-1", strings.TrimSpace(runGitCommand(t, childPath, "config", "--get", "branch.part-2.merge")))
	assert.Equal(t, "part-1", strings.TrimSpace(runGitCommand(t, childPath, "rev-parse", "--abbrev-ref", "part-2@{upstream}")))

	calls := readFakeGhLog(t, logPath)
	assert.Equal(t, []string{
		"stack view --json",
		"stack add part-2",
	}, calls)
}

func TestStackAddInitializesStackWhenParentNotInStack(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	parentPath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, logPath := installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  echo "branch part-1 is not part of a stack" >&2
  exit 1
fi
exit 0
`)
	runtime := env.runtime
	runtime.CurrentDirectory = parentPath
	runtime.GhExecutable = ghPath

	childPath, err := runtime.StackAdd(t.Context(), &bytes.Buffer{}, io.Discard, "part-2", testCreateReporters())
	require.NoError(t, err)
	assert.Equal(t, env.worktreePath("part-2"), childPath)

	calls := readFakeGhLog(t, logPath)
	assert.Equal(t, []string{
		"stack view --json",
		"stack init --base main part-1 part-2",
	}, calls)
}

func TestStackAddFailsFastWhenGhStackExtensionMissing(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	parentPath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, _ := installFakeGh(t, `
echo 'unknown command "stack" for "gh"' >&2
exit 1
`)
	runtime := env.runtime
	runtime.CurrentDirectory = parentPath
	runtime.GhExecutable = ghPath

	_, err = runtime.StackAdd(t.Context(), &bytes.Buffer{}, io.Discard, "part-2", testCreateReporters())
	require.ErrorContains(t, err, `unknown command "stack"`)
	assert.NoDirExists(t, env.worktreePath("part-2"))
}

func TestStackAddRollsBackOnRegistrationFailure(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	parentPath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, _ := installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-1","branches":[{"name":"part-1","isCurrent":true}]}'
  exit 0
fi
echo "must be on topmost branch" >&2
exit 1
`)
	runtime := env.runtime
	runtime.CurrentDirectory = parentPath
	runtime.GhExecutable = ghPath

	_, err = runtime.StackAdd(t.Context(), &bytes.Buffer{}, io.Discard, "part-2", testCreateReporters())
	require.ErrorContains(t, err, "must be on topmost branch")
	assert.NoDirExists(t, env.worktreePath("part-2"))
}
