package timber

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStackPushForwardsFlagsAndStreamsOutput(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	worktreePath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, logPath := installFakeGh(t, `
echo "pushed stack"
exit 0
`)
	runtime := env.runtime
	runtime.CurrentDirectory = worktreePath
	runtime.GhExecutable = ghPath

	var stdout, stderr bytes.Buffer
	err = runtime.StackPush(t.Context(), strings.NewReader(""), &stdout, &stderr, StackPushOptions{
		Remote:   "upstream",
		NoAtomic: true,
	})
	require.NoError(t, err)

	assert.Equal(t, "pushed stack", strings.TrimSpace(stdout.String()))
	assert.Equal(t, []string{"stack push --remote upstream --no-atomic"}, readFakeGhLog(t, logPath))
}

func TestStackSubmitForwardsFlagsForExistingStack(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	worktreePath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, logPath := installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '{"trunk":"main","currentBranch":"part-1","branches":[{"name":"part-1","isCurrent":true}]}'
  exit 0
fi
echo "submitted stack"
exit 0
`)
	runtime := env.runtime
	runtime.CurrentDirectory = worktreePath
	runtime.GhExecutable = ghPath

	var stdout, stderr bytes.Buffer
	err = runtime.StackSubmit(t.Context(), strings.NewReader(""), &stdout, &stderr, StackSubmitOptions{
		Auto:     true,
		Open:     true,
		Remote:   "origin",
		NoAtomic: true,
	})
	require.NoError(t, err)

	assert.Equal(t, "submitted stack", strings.TrimSpace(stdout.String()))
	assert.Equal(t, []string{
		"stack view --json",
		"stack submit --auto --open --remote origin --no-atomic",
	}, readFakeGhLog(t, logPath))
}

func TestStackSubmitInitializesStackWhenMissing(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	worktreePath, err := env.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, "part-1"), "", false, "", testCreateReporters())
	require.NoError(t, err)

	ghPath, logPath := installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  echo "not in a stack" >&2
  exit 1
fi
exit 0
`)
	runtime := env.runtime
	runtime.CurrentDirectory = worktreePath
	runtime.GhExecutable = ghPath

	var stdout, stderr bytes.Buffer
	err = runtime.StackSubmit(t.Context(), strings.NewReader(""), &stdout, &stderr, StackSubmitOptions{Draft: true})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"stack view --json",
		"stack init --base main part-1",
		"stack submit --draft",
	}, readFakeGhLog(t, logPath))
}
