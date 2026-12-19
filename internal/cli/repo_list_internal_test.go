package cli

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoListShowsEmptyOriginWhenRemoteIsMissing(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)

	barePath := repoTestBarePath(runtime, "local")
	require.NoError(t, os.MkdirAll(filepath.Dir(barePath), 0o755))
	runGitCommand(t, resolvedTempDir(t), "init", "--bare", barePath)

	result := runTimberCommandWithRuntime(t, runtime, "repo", "list")
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stdout, "Origin Alias")
	assert.Contains(t, result.stdout, "local")
	assert.NotContains(t, result.stdout, filepath.Join("~", "worktrees", "local", ".git"))
}

func TestRepoListShowsCompletedTODOsIncludingLegacyNotes(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	writeTodoFile(t, filepath.Join(repository.barePath, "TODO.md"), "- [ ] Open\n- [x] Done\n")
	writeTodoFile(t, filepath.Join(repository.barePath, "TODO.repo.md"), "- [x] Legacy done\n")

	result := repository.runTimber(t, "repo", "list")
	require.NoError(t, result.err, result.stderr)
	assert.Contains(t, result.stdout, "Todo")
	assert.Contains(t, result.stdout, "2/3")
}

func TestRepoListJSONReportsRegistrations(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	for _, registration := range []struct {
		name   string
		alias  string
		origin string
		todo   string
	}{
		{name: "alpha", origin: "git@github.com:zulu/project.git"},
		{name: "beta", alias: "aardvark", origin: "https://github.com/zulu/other.git", todo: "- [x] Done\n- [ ] Open\n"},
		{name: "local"},
	} {
		barePath := repoTestBarePath(runtime, registration.name)
		require.NoError(t, os.MkdirAll(filepath.Dir(barePath), 0o755))
		runGitCommand(t, runtime.HomeDirectory, "init", "--bare", barePath)
		if registration.origin != "" {
			runGitCommand(t, barePath, "remote", "add", "origin", registration.origin)
		}
		if registration.alias != "" {
			runGitCommand(t, barePath, "config", "--local", "timber.alias", registration.alias)
		}
		if registration.todo != "" {
			writeTodoFile(t, filepath.Join(barePath, "TODO.md"), registration.todo)
		}
	}

	result := runTimberCommandWithRuntime(t, runtime, "repo", "ls", "--json")
	require.NoError(t, result.err, result.stderr)
	assert.JSONEq(t, `[
		{"name": "local", "alias": "", "origin": "", "todo": {"done": 0, "total": 0}},
		{"name": "beta", "alias": "aardvark", "origin": "https://github.com/zulu/other.git", "todo": {"done": 1, "total": 2}},
		{"name": "alpha", "alias": "zulu/project", "origin": "git@github.com:zulu/project.git", "todo": {"done": 0, "total": 0}}
	]`, result.stdout)

	byName := runTimberCommandWithRuntime(t, runtime, "repo", "list", "--json", "--sort-name")
	require.NoError(t, byName.err, byName.stderr)
	var records []struct {
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal([]byte(byName.stdout), &records))
	names := make([]string, 0, len(records))
	for _, record := range records {
		names = append(names, record.Name)
	}
	assert.Equal(t, []string{"alpha", "beta", "local"}, names)
}

func TestRepoListJSONPrintsEmptyArray(t *testing.T) {
	t.Parallel()
	result := runTimberCommandWithRuntime(t, testRuntime(t), "repo", "ls", "--json")
	require.NoError(t, result.err, result.stderr)
	assert.JSONEq(t, "[]", result.stdout)
}

func TestRepoListJSONRejectsQuiet(t *testing.T) {
	t.Parallel()
	result := runTimberCommandWithRuntime(t, testRuntime(t), "repo", "ls", "--quiet", "--json")
	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), "quiet")
	assert.Contains(t, result.err.Error(), "json")
}

func TestRepoListSortOrder(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	home := runtime.HomeDirectory
	for _, repo := range []struct {
		name   string
		alias  string
		origin string
	}{
		{name: "alpha", origin: "git@github.com:zulu/project.git"},
		{name: "zeta", origin: "https://github.com/bravo/project.git"},
		{name: "beta", alias: "aardvark", origin: "https://github.com/zulu/other.git"},
		{name: "gamma", alias: "aardvark"},
		{name: "local"},
	} {
		barePath := repoTestBarePath(runtime, repo.name)
		require.NoError(t, os.MkdirAll(filepath.Dir(barePath), 0o755))
		runGitCommand(t, home, "init", "--bare", barePath)
		if repo.origin != "" {
			runGitCommand(t, barePath, "remote", "add", "origin", repo.origin)
		}
		if repo.alias != "" {
			runGitCommand(t, barePath, "config", "--local", "timber.alias", repo.alias)
		}
	}

	for _, testCase := range []struct {
		name  string
		flags []string
		want  []string
	}{
		{name: "alias", want: []string{"local", "beta", "gamma", "zeta", "alpha"}},
		{name: "name", flags: []string{"--sort-name"}, want: []string{"alpha", "beta", "gamma", "local", "zeta"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			for _, quiet := range []string{"", "-q", "--quiet"} {
				t.Run("quiet="+quiet, func(t *testing.T) {
					args := append([]string{"repo", "list"}, testCase.flags...)
					if quiet != "" {
						args = append(args, quiet)
					}
					result := runTimberCommandWithRuntime(t, runtime, args...)
					require.NoError(t, result.err, result.stderr)
					if quiet != "" {
						assert.Equal(t, strings.Join(testCase.want, "\n")+"\n", result.stdout)
						return
					}
					previous := -1
					for _, name := range testCase.want {
						position := strings.Index(result.stdout, name)
						require.Greater(t, position, previous, "repository %s out of order in %s", name, result.stdout)
						previous = position
					}
				})
			}
		})
	}
}
