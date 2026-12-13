package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// repoPathForTodo returns the shared TODO list path of a test repository.
func repoPathForTodo(repository testRepository) string {
	return filepath.Join(repository.barePath, "TODO.md")
}

func readTodoFile(t *testing.T, path string) string {
	t.Helper()

	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(contents)
}

func TestTodoPruneRemovesCompletedRepositoryItems(t *testing.T) {
	t.Parallel()

	const branchName = "feature/todo-prune-repo"
	repository := newTestRepository(t)
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, branchName)).err)

	repoTodo := repoPathForTodo(repository)
	worktreeTodo := todoPathForWorktree(t, repository.worktreePath(branchName))
	const worktreeContents = "- [x] Worktree done\n- [ ] Worktree open\n"
	writeTodoFile(t, repoTodo, "- [x] Done\n  - [x] Child\n    - note for Child\n- [ ] Open\n")
	writeTodoFile(t, worktreeTodo, worktreeContents)

	result := repository.runTimber(t, "todo", "prune", at(testRepoName, ""))
	require.NoError(t, result.err, result.stderr)

	assert.Empty(t, result.stdout)
	assert.Equal(t, "- [ ] Open\n", readTodoFile(t, repoTodo))
	assert.Equal(t, worktreeContents, readTodoFile(t, worktreeTodo))
	assert.Contains(t, result.stderr, "pruned 2 completed items")
	assert.Contains(t, result.stderr, repoTodo)
}

func TestTodoPruneKeepsCompletedItemWithOpenChild(t *testing.T) {
	t.Parallel()

	repository := newTestRepository(t)
	repoTodo := repoPathForTodo(repository)
	writeTodoFile(t, repoTodo, "- [x] Parent\n  - [ ] Open child\n  - [x] Done child\n")

	result := repository.runTimber(t, "todo", "prune", at(testRepoName, ""))
	require.NoError(t, result.err, result.stderr)

	assert.Equal(t, "- [x] Parent\n  - [ ] Open child\n", readTodoFile(t, repoTodo))
	assert.Contains(t, result.stderr, "pruned 1 completed item")
	assert.Contains(t, result.stderr, "kept 1 completed item with open children")
	assert.Contains(t, result.stderr, "Parent")
}

func TestTodoPruneWorktreeListOnly(t *testing.T) {
	t.Parallel()

	const branchName = "feature/todo-prune-worktree"
	repository := newTestRepository(t)
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, branchName)).err)

	worktreePath := repository.worktreePath(branchName)
	worktreeTodo := todoPathForWorktree(t, worktreePath)
	const repoContents = "- [x] Repo done\n"
	writeTodoFile(t, repoPathForTodo(repository), repoContents)
	writeTodoFile(t, worktreeTodo, "- [x] Worktree done\n- [ ] Worktree open\n")

	result := repository.runTimberFrom(t, worktreePath, "todo", "prune", "--worktree")
	require.NoError(t, result.err, result.stderr)

	assert.Equal(t, "- [ ] Worktree open\n", readTodoFile(t, worktreeTodo))
	assert.Equal(t, repoContents, readTodoFile(t, repoPathForTodo(repository)))
	assert.Empty(t, runGitCommand(t, worktreePath, "status", "--porcelain"))
}

func TestTodoPruneBothLists(t *testing.T) {
	t.Parallel()

	const branchName = "feature/todo-prune-both"
	repository := newTestRepository(t)
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, branchName)).err)

	worktreePath := repository.worktreePath(branchName)
	repoTodo := repoPathForTodo(repository)
	worktreeTodo := todoPathForWorktree(t, worktreePath)
	writeTodoFile(t, repoTodo, "- [x] Repo done\n- [ ] Repo open\n")
	writeTodoFile(t, worktreeTodo, "- [x] Worktree done\n- [ ] Worktree open\n")

	result := repository.runTimberFrom(t, worktreePath, "todo", "prune", "--both")
	require.NoError(t, result.err, result.stderr)

	assert.Equal(t, "- [ ] Repo open\n", readTodoFile(t, repoTodo))
	assert.Equal(t, "- [ ] Worktree open\n", readTodoFile(t, worktreeTodo))
	assert.Contains(t, result.stderr, repoTodo)
	assert.Contains(t, result.stderr, worktreeTodo)
}

func TestTodoPruneDryRunLeavesList(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"--dry-run", "-n"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()

			repository := newTestRepository(t)
			repoTodo := repoPathForTodo(repository)
			const contents = "- [x] Done\n- [ ] Open\n"
			writeTodoFile(t, repoTodo, contents)

			result := repository.runTimber(t, "todo", "prune", at(testRepoName, ""), flag)
			require.NoError(t, result.err, result.stderr)

			assert.Equal(t, contents, readTodoFile(t, repoTodo))
			assert.Contains(t, result.stderr, "would prune 1 completed item")
			assert.Contains(t, result.stderr, "  - Done")
			assert.NotContains(t, result.stderr, "pruned ")
		})
	}
}

func TestTodoPruneMissingListCreatesNothing(t *testing.T) {
	t.Parallel()

	repository := newTestRepository(t)

	result := repository.runTimber(t, "todo", "prune", at(testRepoName, ""))
	require.NoError(t, result.err, result.stderr)

	assert.Contains(t, result.stderr, "nothing to prune")
	assert.NoFileExists(t, repoPathForTodo(repository))
}

func TestTodoPruneMigratesLegacyRepoList(t *testing.T) {
	t.Parallel()

	repository := newTestRepository(t)
	legacy := filepath.Join(repository.barePath, "TODO.repo.md")
	writeTodoFile(t, legacy, "- [x] Legacy done\n- [ ] Legacy open\n")

	result := repository.runTimber(t, "todo", "prune", at(testRepoName, ""))
	require.NoError(t, result.err, result.stderr)

	assert.NoFileExists(t, legacy)
	assert.Equal(t, "- [ ] Legacy open\n", readTodoFile(t, repoPathForTodo(repository)))
}

func TestTodoPruneWorktreeNamedPruneStillResolves(t *testing.T) {
	t.Parallel()

	const branchName = "prune"
	repository := newTestRepository(t)
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, branchName)).err)
	expected := todoPathForWorktree(t, repository.worktreePath(branchName))

	result := repository.runTimber(t, "todo", at(testRepoName, branchName), "--worktree", "--path")
	require.NoError(t, result.err, result.stderr)

	assert.Equal(t, expected, strings.TrimSpace(result.stdout))
}

func TestTodoPruneSubcommandRunsInsideWorktreeNamedPrune(t *testing.T) {
	t.Parallel()

	const branchName = "prune"
	repository := newTestRepository(t)
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, branchName)).err)

	worktreePath := repository.worktreePath(branchName)
	worktreeTodo := todoPathForWorktree(t, worktreePath)
	writeTodoFile(t, worktreeTodo, "- [x] Done\n- [ ] Open\n")

	result := repository.runTimberFrom(t, worktreePath, "todo", "prune", "--worktree")
	require.NoError(t, result.err, result.stderr)

	assert.Equal(t, "- [ ] Open\n", readTodoFile(t, worktreeTodo))
}
