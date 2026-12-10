package timber

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func recordingPruneReporters(dryRuns *[]string, removals *[]string) PruneReporters {
	return PruneReporters{
		DryRun: func(_ io.Writer, name, repo, _ string) error {
			*dryRuns = append(*dryRuns, fmt.Sprintf("%s@%s", name, repo))
			return nil
		},
		Removal: func(_ io.Writer, name, _, _ string, current bool) error {
			*removals = append(*removals, fmt.Sprintf("%s:%t", name, current))
			return nil
		},
	}
}

func TestStackPruneRemovesAllMergedWorktreesAndDissolvesStack(t *testing.T) {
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
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "squash-merged 1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "squash-merged 2")
	commitFileInWorktree(t, part3Path, "p3.txt", "3\n", "squash-merged 3")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-2",
		Branches: []StackViewBranch{
			{Name: "part-1", IsMerged: true},
			{Name: "part-2", IsCurrent: true, IsMerged: true},
			{Name: "part-3", IsMerged: true},
		},
	})
	runtime.CurrentDirectory = part2Path
	runtime.GhExecutable = ghPath

	var dryRuns, removals []string
	err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{}, recordingPruneReporters(&dryRuns, &removals))
	require.NoError(t, err)

	assert.NoDirExists(t, part1Path)
	assert.NoDirExists(t, part2Path)
	assert.NoDirExists(t, part3Path)
	assert.Equal(t, []string{"part-1:false", "part-2:true", "part-3:false"}, removals)
	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
	}, readFakeGhLog(t, logPath))
}

func TestStackPrunePartialStackReparentsAndReregistersRemaining(t *testing.T) {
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
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "merged 1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "merged 2")
	commitFileInWorktree(t, part3Path, "p3.txt", "3\n", "open 3")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true, IsMerged: true},
			{Name: "part-2", IsMerged: true},
			{Name: "part-3"},
		},
	})
	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = ghPath

	var dryRuns, removals []string
	err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{}, recordingPruneReporters(&dryRuns, &removals))
	require.NoError(t, err)

	assert.NoDirExists(t, part1Path)
	assert.NoDirExists(t, part2Path)
	assert.DirExists(t, part3Path)
	assert.Equal(t, "origin/main", strings.TrimSpace(runGitCommand(t, part3Path, "rev-parse", "--abbrev-ref", "part-3@{upstream}")))
	assert.Equal(t, []string{"part-1:true", "part-2:false"}, removals)
	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
		"stack init --base main part-3",
	}, readFakeGhLog(t, logPath))
}

func TestStackPruneDetectsMergedBranchViaGitTrunkContainment(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "merged via git")
	runGitCommand(t, part1Path, "push", "origin", "part-1:main")
	runGitCommand(t, part2Path, "rebase", "part-1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "unmerged")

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

	var dryRuns, removals []string
	err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{}, recordingPruneReporters(&dryRuns, &removals))
	require.NoError(t, err)

	assert.NoDirExists(t, part1Path)
	assert.DirExists(t, part2Path)
	assert.Equal(t, "origin/main", strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "--abbrev-ref", "part-2@{upstream}")))
	assert.Equal(t, []string{"part-1:true"}, removals)
	assert.Equal(t, []string{
		"stack view --json",
		"stack unstack --local",
		"stack init --base main part-2",
	}, readFakeGhLog(t, logPath))
}

func TestStackPruneRefusesDirtyOrOpenTodoBeforeMutatingAndAllowsForce(t *testing.T) {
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
				require.NoError(t, os.WriteFile(filepath.Join(gitDir, "TODO.md"), []byte("- [ ] wrap up\n"), 0o644))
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

			_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
			require.NoError(t, err)

			part1Path := env.worktreePath("part-1")
			part2Path := env.worktreePath("part-2")
			tc.mutate(t, part2Path)

			ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
				Trunk:         "main",
				CurrentBranch: "part-1",
				Branches: []StackViewBranch{
					{Name: "part-1", IsCurrent: true, IsMerged: true},
					{Name: "part-2", IsMerged: true},
				},
			})
			runtime.CurrentDirectory = part1Path
			runtime.GhExecutable = ghPath

			var dryRuns, removals []string
			err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{}, recordingPruneReporters(&dryRuns, &removals))
			require.ErrorContains(t, err, tc.wantError)
			assert.DirExists(t, part1Path)
			assert.DirExists(t, part2Path)
			assert.Empty(t, removals)
			assert.Equal(t, []string{"stack view --json"}, readFakeGhLog(t, logPath))

			err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{Force: true}, recordingPruneReporters(&dryRuns, &removals))
			require.NoError(t, err)
			assert.NoDirExists(t, part1Path)
			assert.NoDirExists(t, part2Path)
		})
	}
}

func TestStackPruneDryRunListsMergedWithoutMutating(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "unmerged")

	ghPath, logPath := installFakeStackViewAndLogGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true, IsMerged: true},
			{Name: "part-2"},
		},
	})
	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = ghPath

	var dryRuns, removals []string
	err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{DryRun: true}, recordingPruneReporters(&dryRuns, &removals))
	require.NoError(t, err)

	assert.Equal(t, []string{"part-1@" + testRepoName}, dryRuns)
	assert.Empty(t, removals)
	assert.DirExists(t, part1Path)
	assert.DirExists(t, part2Path)
	assert.Equal(t, []string{"stack view --json"}, readFakeGhLog(t, logPath))
}

func TestStackPruneNoOpsWhenNoBranchesAreMerged(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "unmerged 1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "unmerged 2")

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

	var dryRuns, removals []string
	err = runtime.StackPrune(t.Context(), strings.NewReader(""), io.Discard, "", StackPruneOptions{}, recordingPruneReporters(&dryRuns, &removals))
	require.NoError(t, err)

	assert.Empty(t, removals)
	assert.DirExists(t, part1Path)
	assert.DirExists(t, part2Path)
	assert.Equal(t, []string{"stack view --json"}, readFakeGhLog(t, logPath))
}
