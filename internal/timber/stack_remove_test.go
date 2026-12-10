package timber

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func installFakeStackViewAndLogGh(t *testing.T, view StackView) (string, string) {
	t.Helper()
	payload, err := json.Marshal(view)
	require.NoError(t, err)
	return installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '`+string(payload)+`'
  exit 0
fi
exit 0
`)
}

func TestStackRemoveMiddleLayerReparentsAndRebasesUpperLayer(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2", "part-3"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	part3Path := env.worktreePath("part-3")

	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "part 1")
	runGitCommand(t, part2Path, "rebase", "part-1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "part 2")
	runGitCommand(t, part3Path, "rebase", "part-2")
	commitFileInWorktree(t, part3Path, "p3.txt", "3\n", "part 3")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-2",
		Branches: []StackViewBranch{
			{Name: "part-1"},
			{Name: "part-2", IsCurrent: true},
			{Name: "part-3"},
		},
	})
	runtime.CurrentDirectory = part2Path
	runtime.GhExecutable = ghPath

	result, err := runtime.StackRemove(t.Context(), strings.NewReader(""), "", true)
	require.NoError(t, err)
	assert.Equal(t, "part-2", result.Name)
	assert.Equal(t, part2Path, result.Path)
	assert.True(t, result.RemovingCurrentDirectory)
	assert.NoDirExists(t, part2Path)

	// part-3 now tracks part-1, keeps p1.txt and p3.txt, and no longer has p2.txt.
	assert.Equal(t, "part-1", strings.TrimSpace(runGitCommand(t, part3Path, "rev-parse", "--abbrev-ref", "part-3@{upstream}")))
	assert.FileExists(t, filepath.Join(part3Path, "p1.txt"))
	assert.NoFileExists(t, filepath.Join(part3Path, "p2.txt"))
	assert.FileExists(t, filepath.Join(part3Path, "p3.txt"))

	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
		"stack init --base main part-1 part-3",
	}, readFakeGhLog(t, logPath))
}

func TestStackRemoveBottomLayerReparentsChildToTrunk(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")

	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "part 1")
	runGitCommand(t, part2Path, "rebase", "part-1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "part 2")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true},
			{Name: "part-2"},
		},
	})
	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = ghPath

	_, err = runtime.StackRemove(t.Context(), strings.NewReader(""), "", true)
	require.NoError(t, err)
	assert.NoDirExists(t, part1Path)

	assert.Equal(t, "origin/main", strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "--abbrev-ref", "part-2@{upstream}")))
	assert.NoFileExists(t, filepath.Join(part2Path, "p1.txt"))
	assert.FileExists(t, filepath.Join(part2Path, "p2.txt"))

	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
		"stack init --base main part-2",
	}, readFakeGhLog(t, logPath))
}

func TestStackRemoveLastRemainingBranchDissolvesLocalStack(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "only-part")}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	onlyPath := env.worktreePath("only-part")
	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "only-part",
		Branches:      []StackViewBranch{{Name: "only-part", IsCurrent: true}},
	})
	runtime.CurrentDirectory = onlyPath
	runtime.GhExecutable = ghPath

	_, err = runtime.StackRemove(t.Context(), strings.NewReader(""), "", false)
	require.NoError(t, err)
	assert.NoDirExists(t, onlyPath)
	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
	}, readFakeGhLog(t, logPath))
}

func TestStackRemoveRefusesUnmergedWithoutForceBeforeMutating(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "unmerged commit")
	runGitCommand(t, part2Path, "rebase", "part-1")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true},
			{Name: "part-2"},
		},
	})
	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = ghPath

	_, err = runtime.StackRemove(t.Context(), strings.NewReader(""), "", false)
	require.ErrorContains(t, err, "not merged")

	// Nothing was mutated: part-1 still exists, part-2 still tracks part-1, and unstack was not called.
	assert.DirExists(t, part1Path)
	assert.Equal(t, "part-1", strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "--abbrev-ref", "part-2@{upstream}")))
	assert.Equal(t, []string{"stack view --json"}, readFakeGhLog(t, logPath))
}

func TestStackRemoveAllowsMergedBranchWithoutGitContainment(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1")}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "squash-merged commit")
	// Simulate a remote branch that was deleted and pruned after merge.
	runGitCommand(t, part1Path, "config", "branch.part-1.remote", "origin")
	runGitCommand(t, part1Path, "config", "branch.part-1.merge", "refs/heads/part-1")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true, IsMerged: true},
		},
	})
	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = ghPath

	result, err := runtime.StackRemove(t.Context(), strings.NewReader(""), "", false)
	require.NoError(t, err)
	assert.Equal(t, "part-1", result.Name)
	assert.NoDirExists(t, part1Path)
	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
	}, readFakeGhLog(t, logPath))
}

func TestStackRemoveRefusesMergedBranchWhenDirtyOrOpenTodo(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		mutate    func(t *testing.T, worktreePath string)
		wantError string
	}{
		{
			name: "dirty worktree",
			mutate: func(t *testing.T, worktreePath string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(worktreePath, "dirty.txt"), []byte("dirty\n"), 0o644))
			},
			wantError: "not clean",
		},
		{
			name: "unresolved todo",
			mutate: func(t *testing.T, worktreePath string) {
				t.Helper()
				gitDir := strings.TrimSpace(runGitCommand(t, worktreePath, "rev-parse", "--absolute-git-dir"))
				require.NoError(t, os.WriteFile(filepath.Join(gitDir, "TODO.md"), []byte("- [ ] finish cleanup\n"), 0o644))
			},
			wantError: "unresolved TODO",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := newTestRepository(t)
			ghInit, _ := installFakeGh(t, "exit 0")
			runtime := env.runtime
			runtime.GhExecutable = ghInit

			_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1")}, StackInitOptions{}, testCreateReporters())
			require.NoError(t, err)

			part1Path := env.worktreePath("part-1")
			commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "squash-merged commit")
			tc.mutate(t, part1Path)

			ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
				Trunk:         "main",
				CurrentBranch: "part-1",
				Branches: []StackViewBranch{
					{Name: "part-1", IsCurrent: true, IsMerged: true},
				},
			})
			runtime.CurrentDirectory = part1Path
			runtime.GhExecutable = ghPath

			_, err = runtime.StackRemove(t.Context(), strings.NewReader(""), "", false)
			require.ErrorContains(t, err, tc.wantError)
			assert.DirExists(t, part1Path)
			assert.Equal(t, []string{"stack view --json"}, readFakeGhLog(t, logPath))
		})
	}
}
