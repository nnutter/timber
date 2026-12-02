package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBatchWorktreeLifecycle(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	const other = "team/other"
	registerAdditionalRepo(t, repository, other)

	result := repository.runTimber(t, "create", "wave@repo", "--repo", "missing", "--repo", other, "--repo", testRepoName)
	require.ErrorContains(t, result.err, "1 of 3 worktree operations failed")
	assert.Contains(t, result.stderr, `unknown repository "missing"`)
	assert.Equal(t, 2, strings.Count(ansi.Strip(result.stderr), "created"))
	repository.assertPathPresent(t, repository.worktreePath("wave"))
	assert.DirExists(t, filepath.Join(repository.worktreeRoot, other, "wave", "other"))

	result = repository.runTimber(t, "create", "wave", "--repo", testRepoName, "--repo", other)
	require.NoError(t, result.err, result.stderr)
	assert.Equal(t, 2, strings.Count(result.stderr, "already exists"))

	result = repository.runTimber(t, "batch", "create", "second", "--repo", testRepoName, "--repo", other)
	require.NoError(t, result.err, result.stderr)
	result = repository.runTimber(t, "create", "solo@repo")
	require.NoError(t, result.err, result.stderr)

	result = repository.runTimber(t, "list", "@"+other, "--batches", "--sort", "worktree")
	require.NoError(t, result.err, result.stderr)
	tables := strings.Split(ansi.Strip(strings.TrimSpace(result.stdout)), "\n\n")
	require.Len(t, tables, 2)
	assert.Contains(t, tables[0], "second")
	assert.Contains(t, tables[1], "wave")

	result = repository.runTimber(t, "list", "--batches", "--json")
	require.NoError(t, result.err, result.stderr)
	var listed []struct {
		Name    string `json:"name"`
		Repo    string `json:"repo"`
		InBatch bool   `json:"in_batch"`
	}
	require.NoError(t, json.Unmarshal([]byte(result.stdout), &listed))
	var members []string
	for _, item := range listed {
		assert.True(t, item.InBatch)
		members = append(members, item.Name+"@"+item.Repo)
	}
	assert.ElementsMatch(t, []string{"wave@repo", "second@repo", "wave@" + other, "second@" + other}, members)

	repository.writeFileInWorktree(t, "wave", "dirty.txt", "dirty\n")
	result = repository.runTimber(t, "remove", "wave@repo", "--repo", other)
	require.ErrorContains(t, result.err, "1 of 2 worktree operations failed")
	assert.Contains(t, result.stderr, "not clean")
	repository.assertPathPresent(t, repository.worktreePath("wave"))
	assert.NoDirExists(t, filepath.Join(repository.worktreeRoot, other, "wave", "other"))

	result = repository.runTimber(t, "remove", "wave", "--repo", testRepoName, "--repo", other, "--force")
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stderr, "already removed")
	repository.assertPathMissing(t, repository.worktreePath("wave"))
}
