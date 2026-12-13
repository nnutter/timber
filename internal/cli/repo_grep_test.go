package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// grepCLIRepository registers one repository whose origin/HEAD contains
// notes.md, so the grep tests exercise more than the fixture README.
func grepCLIRepository(t *testing.T) testRepository {
	t.Helper()
	repository := newTestRepository(t)
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, "grep")).err)
	repository.commitFileInWorktree(t, "grep", "notes.md", "alpha beta\nsecond: line\n")
	repository.mergeWorktreeBranch(t, "grep")
	return repository
}

func TestRepoGrepSearchesEveryRepository(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")

	result := repository.runTimber(t, "repo", "grep", "initial")

	require.NoError(t, result.err, result.stderr)
	assert.Equal(t, "other:README.md:initial\nrepo:README.md:initial\n", result.stdout)
}

func TestRepoGrepOutputFormats(t *testing.T) {
	t.Parallel()
	repository := grepCLIRepository(t)

	for _, testCase := range []struct {
		name string
		args []string
		want string
	}{
		{name: "default", args: []string{"initial"}, want: "repo:README.md:initial\n"},
		{name: "line numbers", args: []string{"-n", "initial"}, want: "repo:README.md:1:initial\n"},
		{name: "files with matches", args: []string{"-l", "initial"}, want: "repo:README.md\n"},
		{name: "files with matches wins", args: []string{"-l", "-n", "initial"}, want: "repo:README.md\n"},
		{name: "colon in content", args: []string{"-n", "second"}, want: "repo:notes.md:2:second: line\n"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			args := append([]string{"repo", "grep"}, testCase.args...)
			result := repository.runTimber(t, args...)
			require.NoError(t, result.err, result.stderr)
			assert.Equal(t, testCase.want, result.stdout)
		})
	}
}

func TestRepoGrepSelectsRepositories(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")

	onlyOther := repository.runTimber(t, "repo", "grep", "initial", "--repo", "other")
	require.NoError(t, onlyOther.err, onlyOther.stderr)
	assert.Equal(t, "other:README.md:initial\n", onlyOther.stdout)

	duplicate := repository.runTimber(t, "repo", "grep", "initial", "--repo", testRepoName, "--repo", testRepoName)
	require.NoError(t, duplicate.err, duplicate.stderr)
	assert.Equal(t, "repo:README.md:initial\n", duplicate.stdout)
}

func TestRepoGrepUsesPathspecs(t *testing.T) {
	t.Parallel()
	repository := grepCLIRepository(t)

	withSeparator := repository.runTimber(t, "repo", "grep", "initial", "--", "*.md")
	require.NoError(t, withSeparator.err, withSeparator.stderr)
	assert.Equal(t, "repo:README.md:initial\n", withSeparator.stdout)

	withoutSeparator := repository.runTimber(t, "repo", "grep", "alpha", "notes.md")
	require.NoError(t, withoutSeparator.err, withoutSeparator.stderr)
	assert.Equal(t, "repo:notes.md:alpha beta\n", withoutSeparator.stdout)

	excluded := repository.runTimber(t, "repo", "grep", "initial", "--", "*.go")
	require.NoError(t, excluded.err, excluded.stderr)
	assert.Empty(t, excluded.stdout)
}

func TestRepoGrepMatchesFlags(t *testing.T) {
	t.Parallel()
	repository := grepCLIRepository(t)

	for _, testCase := range []struct {
		name string
		args []string
		want string
	}{
		{name: "ignore case", args: []string{"-i", "ALPHA"}, want: "repo:notes.md:alpha beta\n"},
		{
			name: "extended regexp",
			args: []string{"-E", "-n", "alpha|line"},
			want: "repo:notes.md:1:alpha beta\nrepo:notes.md:2:second: line\n",
		},
		{name: "fixed strings", args: []string{"-F", "alpha|beta"}},
		{name: "word regexp", args: []string{"-w", "alph"}},
		{name: "invert match", args: []string{"-v", "alpha", "--", "notes.md"}, want: "repo:notes.md:second: line\n"},
		{
			name: "repeated patterns",
			args: []string{"-e", "alpha", "-e", "second", "-n"},
			want: "repo:notes.md:1:alpha beta\nrepo:notes.md:2:second: line\n",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			args := append([]string{"repo", "grep"}, testCase.args...)
			result := repository.runTimber(t, args...)
			require.NoError(t, result.err, result.stderr)
			assert.Equal(t, testCase.want, result.stdout)
		})
	}
}

func TestRepoGrepFetchesOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	pushCLIRemoteFile(t, repository, "fresh.md", "fresh content\n")

	stale := repository.runTimber(t, "repo", "grep", "fresh content")
	require.NoError(t, stale.err, stale.stderr)
	assert.Empty(t, stale.stdout)

	fetched := repository.runTimber(t, "repo", "grep", "--fetch", "-n", "fresh content")
	require.NoError(t, fetched.err, fetched.stderr)
	assert.Equal(t, "repo:fresh.md:1:fresh content\n", fetched.stdout)
}

func TestRepoGrepSkipsRepositoryWithoutOriginHead(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	addCLIRepoWithoutOrigin(t, repository, "local")

	result := repository.runTimber(t, "repo", "grep", "initial")

	require.NoError(t, result.err, result.stderr)
	assert.Equal(t, "repo:README.md:initial\n", result.stdout)
	assert.Contains(t, result.stderr, "warning:")
	assert.Contains(t, result.stderr, `"local"`)
	assert.Contains(t, result.stderr, "origin/HEAD")
}

func TestRepoGrepRejectsNamedRepositoryWithoutOriginHead(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	addCLIRepoWithoutOrigin(t, repository, "local")

	result := repository.runTimber(t, "repo", "grep", "initial", "--repo", "local")

	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), `"local"`)
	assert.Contains(t, result.err.Error(), "origin/HEAD")
}

func TestRepoGrepWithoutMatchesSucceeds(t *testing.T) {
	t.Parallel()
	result := newTestRepository(t).runTimber(t, "repo", "grep", "not-present")

	require.NoError(t, result.err, result.stderr)
	assert.Empty(t, result.stdout)
}

func TestRepoGrepListsRepositoriesWithMatches(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")
	require.NoError(t, repository.runTimber(t, "create", at(testRepoName, "grep")).err)
	repository.commitFileInWorktree(t, "grep", "notes.md", "alpha beta\nsecond: line\n")
	repository.mergeWorktreeBranch(t, "grep")

	onlyMatching := repository.runTimber(t, "repo", "grep", "--which", "alpha")
	require.NoError(t, onlyMatching.err, onlyMatching.stderr)
	assert.Equal(t, "repo\n", onlyMatching.stdout)

	multipleMatches := repository.runTimber(t, "repo", "grep", "--which", "-E", "alpha|line")
	require.NoError(t, multipleMatches.err, multipleMatches.stderr)
	assert.Equal(t, "repo\n", multipleMatches.stdout)

	everyRepository := repository.runTimber(t, "repo", "grep", "--which", "initial")
	require.NoError(t, everyRepository.err, everyRepository.stderr)
	assert.Equal(t, "other\nrepo\n", everyRepository.stdout)

	noMatches := repository.runTimber(t, "repo", "grep", "--which", "not-present")
	require.NoError(t, noMatches.err, noMatches.stderr)
	assert.Empty(t, noMatches.stdout)
}

func TestRepoGrepRejectsWhichWithOutputFlags(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)

	for _, args := range [][]string{
		{"repo", "grep", "--which", "-l", "initial"},
		{"repo", "grep", "--which", "-n", "initial"},
	} {
		result := repository.runTimber(t, args...)
		require.Error(t, result.err)
		assert.Contains(t, result.err.Error(), "which")
	}
}

func TestRepoGrepRequiresPattern(t *testing.T) {
	t.Parallel()
	result := newTestRepository(t).runTimber(t, "repo", "grep")

	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), "pattern")
}

func TestRepoGrepRejectsUnknownRepository(t *testing.T) {
	t.Parallel()
	result := newTestRepository(t).runTimber(t, "repo", "grep", "initial", "--repo", "nope")

	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), `unknown repository "nope"`)
}

func TestRepoGrepRejectsConflictingPatternFlags(t *testing.T) {
	t.Parallel()
	result := newTestRepository(t).runTimber(t, "repo", "grep", "-F", "-E", "initial")

	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), "extended-regexp")
}

func TestRepoGrepCompletionOffersRegisteredRepos(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")

	stdout := runCompleteWithRuntime(t, repository.runtime, "repo", "grep", "initial", "--repo", "")
	assert.Contains(t, stdout, testRepoName)
	assert.Contains(t, stdout, "other")
}

// pushCLIRemoteFile adds one commit to the repository's remote without
// updating the registered bare repository.
func pushCLIRemoteFile(t *testing.T, repository testRepository, name, contents string) {
	t.Helper()
	parent := resolvedTempDir(t)
	clonePath := filepath.Join(parent, "push")
	runGitCommand(t, parent, "clone", repository.remotePath, clonePath)
	require.NoError(t, os.WriteFile(filepath.Join(clonePath, name), []byte(contents), 0o644))
	runGitCommand(t, clonePath, "add", name)
	runGitCommand(t, clonePath, "commit", "-m", "add "+name)
	runGitCommand(t, clonePath, "push", "origin", "main")
}

// addCLIRepoWithoutOrigin registers a bare repository that has no remote, and
// so no origin/HEAD.
func addCLIRepoWithoutOrigin(t *testing.T, repository testRepository, name string) {
	t.Helper()
	barePath := repoTestBarePath(repository.runtime, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(barePath), 0o755))
	runGitCommand(t, resolvedTempDir(t), "init", "--bare", barePath)
}
