package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoveRemovesEmptyParentDirectories(t *testing.T) {
	t.Parallel()
	const branchName = "feature/nested/path"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.mergeWorktreeBranch(t, branchName)

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)

	testRepository.assertPathMissing(t, filepath.Join(testRepository.worktreeRoot, testRepoName, "feature"))
}

func TestRemoveFailsWhenDirtyWithoutForce(t *testing.T) {
	t.Parallel()
	const branchName = "feature/dirty"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.writeFileInWorktree(t, branchName, "dirty.txt", "dirty\n")

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	contents, err := os.ReadFile(filepath.Join(testRepository.worktreePath(branchName), "dirty.txt"))
	require.NoError(t, err)
	assert.Equal(t, "dirty\n", string(contents))
	runGitCommand(t, testRepository.barePath, "show-ref", "--verify", "refs/heads/"+branchName)
	require.ErrorContains(t, result.err, "not clean")
}

func TestRemoveWithNoArgsRemovesCurrentWorktree(t *testing.T) {
	t.Parallel()
	const branchName = "feature/current"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.mergeWorktreeBranch(t, branchName)

	result := testRepository.runTimberFrom(t, testRepository.worktreePath(branchName), "remove")
	require.NoError(t, result.err, result.stderr)
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
}

func TestRemoveBlocksUnresolvedWorktreeTODOs(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	const name = "feature/unresolved-todos"
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, name)).err)
	path := repository.worktreePath(name)
	worktreeTodo := todoPathForWorktree(t, path)
	const notes = "- [ ] Local task\n- [x] Done\n"
	writeTodoFile(t, worktreeTodo, notes)
	writeTodoFile(t, filepath.Join(repository.barePath, "TODO.md"), "- [ ] Repo task\n")

	result := repository.runTimberFrom(t, path, "remove")
	require.ErrorContains(t, result.err, "1 unresolved TODO")
	repository.assertPathPresent(t, path)
	contents, err := os.ReadFile(worktreeTodo)
	require.NoError(t, err)
	assert.Equal(t, notes, string(contents))
	runGitCommand(t, repository.barePath, "show-ref", "--verify", "refs/heads/"+name)

	writeTodoFile(t, worktreeTodo, "- [x] Local task\n- [x] Done\n")
	result = repository.runTimberFrom(t, path, "remove")
	require.NoError(t, result.err, result.stderr)
	repository.assertPathMissing(t, path)
	repository.assertPathPresent(t, filepath.Join(repository.barePath, "TODO.md"))
}

func TestRemoveWithNoArgsFromSubdirectoryRemovesCurrentWorktree(t *testing.T) {
	t.Parallel()
	const branchName = "feature/subdir"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.mergeWorktreeBranch(t, branchName)

	subDir := filepath.Join(testRepository.worktreePath(branchName), "nested")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	result := testRepository.runTimberFrom(t, subDir, "remove")
	require.NoError(t, result.err, result.stderr)
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
}

func TestRemoveMainWhenInSyncWithUpstream(t *testing.T) {
	t.Parallel()

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, "main")).err)

	result := testRepository.runTimber(t, "remove", at(testRepoName, "main"))
	require.NoError(t, result.err, result.stderr)
	testRepository.assertPathMissing(t, testRepository.worktreePath("main"))
}

func TestRemoveFailsWhenUnmergedWithoutForce(t *testing.T) {
	t.Parallel()
	const branchName = "feature/unmerged"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.commitFileInWorktree(t, branchName, "extra.txt", "extra\n")
	head := runGitCommand(t, testRepository.worktreePath(branchName), "rev-parse", "HEAD")

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	assert.Equal(t, head, runGitCommand(t, testRepository.worktreePath(branchName), "rev-parse", "HEAD"))
	assert.Equal(t, head, runGitCommand(t, testRepository.barePath, "rev-parse", "refs/heads/"+branchName))
	require.ErrorContains(t, result.err, "not merged")
}

func TestRemoveFetchesOriginBeforeCheckingMerged(t *testing.T) {
	t.Parallel()
	const branchName = "feature/stale-merged"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.commitFileInWorktree(t, branchName, "extra.txt", "extra\n")

	// Publish the branch so a separate clone can merge it, then merge
	// and push main there. The managed bare repo never fetches in
	// between, so its origin/main stays stale until remove fetches.
	runGitCommand(t, testRepository.worktreePath(branchName), "push", "origin", branchName)
	updaterPath := filepath.Join(resolvedTempDir(t), "updater")
	runGitCommand(t, filepath.Dir(updaterPath), "clone", testRepository.remotePath, updaterPath)
	runGitCommand(t, updaterPath, "config", "user.name", "Test User")
	runGitCommand(t, updaterPath, "config", "user.email", "test@example.com")
	runGitCommand(t, updaterPath, "fetch", "origin")
	runGitCommand(t, updaterPath, "checkout", "main")
	runGitCommand(t, updaterPath, "merge", "--ff-only", "origin/"+branchName)
	runGitCommand(t, updaterPath, "push", "origin", "main")

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
	testRepository.assertBranchMissing(t, branchName)
}

func TestRemoveForceRemovesDirtyUnmergedWorktree(t *testing.T) {
	t.Parallel()
	const branchName = "feature/force"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.commitFileInWorktree(t, branchName, "extra.txt", "extra\n")
	testRepository.writeFileInWorktree(t, branchName, "dirty.txt", "dirty\n")
	writeTodoFile(t, todoPathForWorktree(t, testRepository.worktreePath(branchName)), "- [ ] Local task\n")

	result := testRepository.runTimber(t, "remove", "--force", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)
	assert.NotContains(t, result.stderr, "also on")
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
	testRepository.assertBranchMissing(t, branchName)
}

func TestRemoveCompletionOffersManagedWorktreeNames(t *testing.T) {
	t.Parallel()
	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, "feature/a")).err)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, "feature/b")).err)

	stdout := runCompleteWithRuntime(t, testRepository.runtime, "remove", "")
	assert.Contains(t, stdout, "feature/a")
	assert.Contains(t, stdout, "feature/b")
}

func TestRemoveCompletionUsesCurrentWorktreeRepoWhenRepoFlagOmitted(t *testing.T) {
	t.Parallel()
	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, "feature/a")).err)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, "feature/b")).err)

	runtime := testRepository.runtime
	runtime.CurrentDirectory = testRepository.worktreePath("feature/a")
	stdout := runCompleteWithRuntime(t, runtime, "remove", "")
	assert.Contains(t, stdout, "feature/a")
	assert.Contains(t, stdout, "feature/b")
}

func TestRemoveCompletionOutsideManagedWorktreeOffersUniqueNames(t *testing.T) {
	t.Parallel()
	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, "feature/a")).err)

	stdout := runCompleteWithRuntime(t, testRepository.runtime, "remove", "")
	assert.Contains(t, stdout, "feature/a")
	assert.NotContains(t, stdout, "feature/a@")
}

func TestRemovePreservesReferenceLikeBranchNames(t *testing.T) {
	t.Parallel()
	const branchName = "refs-like/name"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.mergeWorktreeBranch(t, branchName)

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)
	testRepository.assertBranchMissing(t, branchName)
}

func TestRemoveInfersUniqueRepoOutsideWorktree(t *testing.T) {
	t.Parallel()
	primary := newTestRepository(t)
	registerAdditionalRepo(t, primary, "other")
	require.NoError(t, primary.runTimber(t, "create", at(testRepoName, "feature/login")).err)
	primary.mergeWorktreeBranch(t, "feature/login")

	result := primary.runTimberFrom(t, primary.home, "remove", "feature/login")
	require.NoError(t, result.err, result.stderr)
	primary.assertPathMissing(t, primary.worktreePath("feature/login"))
}

func TestRemoveAutoDetectsRepoFromManagedWorktree(t *testing.T) {
	t.Parallel()
	const branchName = "feature/auto-remove"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.mergeWorktreeBranch(t, branchName)

	result := testRepository.runTimberFrom(t, testRepository.worktreePath(branchName), "remove", branchName)
	require.NoError(t, result.err, result.stderr)
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
}

func TestRemoveAllowsBranchWhenHeadExistsOnRemoteBranch(t *testing.T) {
	t.Parallel()
	const branchName = "feature/pushed"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.commitFileInWorktree(t, branchName, "pushed.txt", "pushed\n")
	runGitCommand(t, testRepository.worktreePath(branchName), "push", "-u", "origin", branchName)

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stderr, "(also on origin/"+branchName+")")
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
	testRepository.assertBranchMissing(t, branchName)
}

func TestRemoveAllowsBranchWhenHeadExistsOnAnotherLocalBranch(t *testing.T) {
	t.Parallel()
	const branchName = "feature/base"
	const otherBranch = "feature/child"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	testRepository.commitFileInWorktree(t, branchName, "shared.txt", "shared\n")
	runGitCommand(t, testRepository.barePath, "branch", otherBranch, branchName)

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stderr, "(also on "+otherBranch+")")
	testRepository.assertPathMissing(t, testRepository.worktreePath(branchName))
	testRepository.assertBranchMissing(t, branchName)
}

func TestRemoveAllowsBranchWithoutUpstreamWhenHeadExistsElsewhere(t *testing.T) {
	t.Parallel()

	runtime := repoInitRuntime(t)
	require.NoError(t, runTimberCommandWithRuntime(t, runtime, "repo", "init", "demo", "-b", "trunk").err)
	require.NoError(t, runTimberCommandWithRuntime(t, runtime, "create", at("demo", "feature/no-commits")).err)

	result := runTimberCommandWithRuntime(t, runtime, "remove", at("demo", "feature/no-commits"))
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stderr, "(also on trunk)")
	assert.NoDirExists(t, repoTestWorktreePath(runtime, "demo", "feature/no-commits"))
}

func TestRemoveReportsOrderedAndCappedObservedBranches(t *testing.T) {
	t.Parallel()
	const branchName = "feature/many"

	testRepository := newTestRepository(t)
	require.NoError(t, testRepository.runTimber(t, "create", at(testRepoName, branchName)).err)
	for _, other := range []string{"other-a", "other-b", "other-c"} {
		runGitCommand(t, testRepository.barePath, "branch", other, branchName)
	}

	result := testRepository.runTimber(t, "remove", at(testRepoName, branchName))
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stderr, "(also on origin/main, main, other-a, +2 more)")
}
