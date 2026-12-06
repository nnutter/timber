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

func commitFileInWorktree(t *testing.T, worktreePath, fileName, content, message string) string {
	t.Helper()
	runGitCommand(t, worktreePath, "config", "user.name", "Test User")
	runGitCommand(t, worktreePath, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(worktreePath, fileName), []byte(content), 0o644))
	runGitCommand(t, worktreePath, "add", fileName)
	runGitCommand(t, worktreePath, "commit", "-m", message)
	return strings.TrimSpace(runGitCommand(t, worktreePath, "rev-parse", "HEAD"))
}

func installFakeStackViewGh(t *testing.T, view StackView) string {
	t.Helper()
	payload, err := json.Marshal(view)
	require.NoError(t, err)
	ghPath, _ := installFakeGh(t, `
if [ "$1" = "stack" ] && [ "$2" = "view" ]; then
  printf '%s\n' '`+string(payload)+`'
  exit 0
fi
exit 0
`)
	return ghPath
}

func advanceRemoteMain(t *testing.T, env testRepository, fileName, content, message string) string {
	t.Helper()
	updaterPath := filepath.Join(resolvedTempDir(t), "updater")
	runGitCommand(t, filepath.Dir(updaterPath), "clone", env.remotePath, updaterPath)
	runGitCommand(t, updaterPath, "config", "user.name", "Test User")
	runGitCommand(t, updaterPath, "config", "user.email", "test@example.com")
	commit := commitFileInWorktree(t, updaterPath, fileName, content, message)
	runGitCommand(t, updaterPath, "push", "origin", "main")
	return commit
}

func TestStackRebaseCascadesAcrossWorktrees(t *testing.T) {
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

	part1Base := strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD"))
	commitFileInWorktree(t, part1Path, "part1.txt", "p1\n", "part 1")
	part1OldTip := strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD"))

	// Make part-2 and part-3 sit on part-1's original commit, then add another commit to part-1.
	runGitCommand(t, part2Path, "rebase", "part-1")
	commitFileInWorktree(t, part2Path, "part2.txt", "p2\n", "part 2")
	part2OldTip := strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "HEAD"))

	runGitCommand(t, part3Path, "rebase", "part-2")
	commitFileInWorktree(t, part3Path, "part3.txt", "p3\n", "part 3")

	// Advance remote main AND amend part-1 so both trunk and lower-layer rebase are exercised.
	remoteTip := advanceRemoteMain(t, env, "trunk.txt", "trunk\n", "advance main")
	commitFileInWorktree(t, part1Path, "part1-extra.txt", "p1b\n", "part 1 follow-up")

	runtime.CurrentDirectory = part2Path
	runtime.GhExecutable = installFakeStackViewGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-2",
		Branches: []StackViewBranch{
			{Name: "part-1", Base: part1Base},
			{Name: "part-2", Base: part1OldTip, IsCurrent: true},
			{Name: "part-3", Base: part2OldTip},
		},
	})

	var stdout, stderr bytes.Buffer
	err = runtime.StackRebase(t.Context(), strings.NewReader(""), &stdout, &stderr, StackRebaseOptions{})
	require.NoError(t, err, stderr.String())

	// Every layer should now descend linearly from remoteTip -> part-1 -> part-2 -> part-3.
	part1Tip := strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD"))
	part2Tip := strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "HEAD"))
	part3Tip := strings.TrimSpace(runGitCommand(t, part3Path, "rev-parse", "HEAD"))

	assert.Equal(t, remoteTip, strings.TrimSpace(runGitCommand(t, part1Path, "merge-base", "origin/main", part1Tip)))
	assert.Equal(t, part1Tip, strings.TrimSpace(runGitCommand(t, part2Path, "merge-base", "part-1", part2Tip)))
	assert.Equal(t, part2Tip, strings.TrimSpace(runGitCommand(t, part3Path, "merge-base", "part-2", part3Tip)))
	assert.FileExists(t, filepath.Join(part3Path, "trunk.txt"))
	assert.FileExists(t, filepath.Join(part3Path, "part1-extra.txt"))
}

func TestStackRebaseUpstackAndDownstackAndNoTrunk(t *testing.T) {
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

	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "p1")
	commitFileInWorktree(t, part2Path, "p2.txt", "2\n", "p2")
	commitFileInWorktree(t, part3Path, "p3.txt", "3\n", "p3")
	advanceRemoteMain(t, env, "trunk.txt", "trunk\n", "advance main")

	part1Before := strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD"))

	runtime.CurrentDirectory = part2Path
	runtime.GhExecutable = installFakeStackViewGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-2",
		Branches: []StackViewBranch{
			{Name: "part-1"},
			{Name: "part-2", IsCurrent: true},
			{Name: "part-3"},
		},
	})

	// --upstack from part-2 rebases part-2 and part-3 onto part-1, leaving part-1 untouched.
	var stderr bytes.Buffer
	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, &stderr, StackRebaseOptions{Upstack: true})
	require.NoError(t, err, stderr.String())
	assert.Equal(t, part1Before, strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD")))
	assert.NoFileExists(t, filepath.Join(part1Path, "trunk.txt"))
	assert.FileExists(t, filepath.Join(part3Path, "p1.txt"))

	// --downstack --no-trunk from part-2 does not fetch/rebase part-1 onto trunk.
	stderr.Reset()
	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, &stderr, StackRebaseOptions{Downstack: true, NoTrunk: true})
	require.NoError(t, err, stderr.String())
	assert.Equal(t, part1Before, strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD")))
}

func TestStackRebaseRejectsDirtyWorktreeBeforeMutating(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")
	commitFileInWorktree(t, part1Path, "p1.txt", "1\n", "p1")
	part1Before := strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD"))
	advanceRemoteMain(t, env, "trunk.txt", "trunk\n", "advance main")

	// Make part-2 dirty.
	require.NoError(t, os.WriteFile(filepath.Join(part2Path, "dirty.txt"), []byte("uncommitted\n"), 0o644))

	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = installFakeStackViewGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true},
			{Name: "part-2"},
		},
	})

	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{})
	require.ErrorContains(t, err, "uncommitted changes")
	// Preflight prevented part-1 from being rebased.
	assert.Equal(t, part1Before, strings.TrimSpace(runGitCommand(t, part1Path, "rev-parse", "HEAD")))
}

func TestStackRebaseConflictContinueAndAbort(t *testing.T) {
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

	commitFileInWorktree(t, part1Path, "shared.txt", "from-part-1\n", "part 1 edits shared")
	commitFileInWorktree(t, part2Path, "shared.txt", "from-part-2\n", "part 2 edits shared")
	commitFileInWorktree(t, part3Path, "part3.txt", "from-part-3\n", "part 3")

	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = installFakeStackViewGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true},
			{Name: "part-2"},
			{Name: "part-3"},
		},
	})

	// First rebase hits conflict in part-2.
	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{NoTrunk: true})
	require.ErrorContains(t, err, "part-2")

	// Test --abort restores clean state.
	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{Abort: true})
	require.NoError(t, err)
	inProgress, err := worktreeHasRebaseInProgress(runtime, part2Path)
	require.NoError(t, err)
	assert.False(t, inProgress)

	// Re-trigger conflict, resolve in part-2, and run --continue to finish part-2 and cascade part-3.
	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{NoTrunk: true})
	require.ErrorContains(t, err, "part-2")

	require.NoError(t, os.WriteFile(filepath.Join(part2Path, "shared.txt"), []byte("resolved\n"), 0o644))
	runGitCommand(t, part2Path, "add", "shared.txt")

	// Run --continue from inside the conflicted (detached) worktree itself.
	continueRuntime := withTestEnvironment(runtime, "GIT_EDITOR=true")
	continueRuntime.CurrentDirectory = part2Path
	err = continueRuntime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{Continue: true})
	require.NoError(t, err)

	part2Tip := strings.TrimSpace(runGitCommand(t, part2Path, "rev-parse", "HEAD"))
	part3Tip := strings.TrimSpace(runGitCommand(t, part3Path, "rev-parse", "HEAD"))
	assert.Equal(t, part2Tip, strings.TrimSpace(runGitCommand(t, part3Path, "merge-base", "part-2", part3Tip)))
}

func TestStackRebaseAvoidsSpuriousConflictsAfterParentAmendOrRebase(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1"), "part-2"}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	part2Path := env.worktreePath("part-2")

	// part-1 creates a file; part-2 builds on part-1 and edits an unrelated file.
	oldPart1Tip := commitFileInWorktree(t, part1Path, "part1.txt", "version 1\n", "part 1")
	runGitCommand(t, part2Path, "rebase", "part-1")
	commitFileInWorktree(t, part2Path, "part2.txt", "part 2\n", "part 2")

	// Amend part-1 so the exact same line in part1.txt changes. A naive
	// `git rebase part-1` in part-2 would replay oldPart1Tip onto the amended
	// part-1 and conflict on part1.txt.
	require.NoError(t, os.WriteFile(filepath.Join(part1Path, "part1.txt"), []byte("version 2\n"), 0o644))
	runGitCommand(t, part1Path, "add", "part1.txt")
	runGitCommand(t, part1Path, "commit", "--amend", "-m", "part 1 amended")

	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = installFakeStackViewGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", IsCurrent: true},
			{Name: "part-2", Base: oldPart1Tip},
		},
	})

	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{NoTrunk: true})
	require.NoError(t, err)

	content, err := os.ReadFile(filepath.Join(part2Path, "part1.txt"))
	require.NoError(t, err)
	assert.Equal(t, "version 2\n", string(content))
	assert.FileExists(t, filepath.Join(part2Path, "part2.txt"))
}

func TestStackRebaseIgnoresStaleTrunkBaseSHAOnBottomLayer(t *testing.T) {
	t.Parallel()

	env := newTestRepository(t)
	staleBase := strings.TrimSpace(runGitCommand(t, env.barePath, "rev-parse", "origin/main"))

	// Advance origin/main with a commit touching a file that part-1 also builds after.
	advanceRemoteMain(t, env, "trunk.txt", "from trunk 1\n", "trunk commit 1")
	advanceRemoteMain(t, env, "trunk.txt", "from trunk 2\n", "trunk commit 2")

	ghInit, _ := installFakeGh(t, "exit 0")
	runtime := env.runtime
	runtime.GhExecutable = ghInit

	_, err := runtime.StackInit(t.Context(), &bytes.Buffer{}, io.Discard, []string{at(testRepoName, "part-1")}, StackInitOptions{}, testCreateReporters())
	require.NoError(t, err)

	part1Path := env.worktreePath("part-1")
	commitFileInWorktree(t, part1Path, "part1.txt", "p1\n", "part 1")

	// Simulate gh stack recording a stale local trunk SHA (older than origin/main).
	runtime.CurrentDirectory = part1Path
	runtime.GhExecutable = installFakeStackViewGh(t, StackView{
		Trunk:         "main",
		CurrentBranch: "part-1",
		Branches: []StackViewBranch{
			{Name: "part-1", Base: staleBase, IsCurrent: true},
		},
	})

	err = runtime.StackRebase(t.Context(), strings.NewReader(""), io.Discard, io.Discard, StackRebaseOptions{})
	require.NoError(t, err)

	// part-1 should still have only its single commit on top of origin/main.
	count := strings.TrimSpace(runGitCommand(t, part1Path, "rev-list", "--count", "origin/main..HEAD"))
	assert.Equal(t, "1", count)
}
