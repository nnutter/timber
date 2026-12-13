package timber

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// grepTestRepository registers one repository whose origin/HEAD contains
// notes.md, so content search has more than the fixture README.
func grepTestRepository(t *testing.T) testRepository {
	t.Helper()
	repository := newTestRepository(t)
	createTestWorktree(t, repository.runtime, testRepoName, "grep")
	repository.commitFileInWorktree(t, "grep", "notes.md", "alpha beta\nsecond: line\n")
	mergeGrepWorktree(t, repository, "grep")
	return repository
}

// mergeGrepWorktree merges branch into main, pushes main, and refreshes the
// managed repository's origin/HEAD.
func mergeGrepWorktree(t *testing.T, repository testRepository, branch string) {
	t.Helper()
	mergePath := filepath.Join(resolvedTempDir(t), "merge-main")
	runGitCommand(t, repository.barePath, "worktree", "add", mergePath, "main")
	runGitCommand(t, mergePath, "merge", "--ff-only", branch)
	runGitCommand(t, mergePath, "push", "origin", "main")
	runGitCommand(t, repository.barePath, "fetch", "origin")
	runGitCommand(t, repository.barePath, "worktree", "remove", mergePath)
}

type repoGrepRecorder struct {
	matches  []RepoGrepMatch
	warnings []error
}

func (x *repoGrepRecorder) reporters() RepoGrepReporters {
	return RepoGrepReporters{
		Match: func(match RepoGrepMatch) error {
			x.matches = append(x.matches, match)
			return nil
		},
		Warning: func(err error) error {
			x.warnings = append(x.warnings, err)
			return nil
		},
	}
}

func TestGrepReposReportsMatchesWithLineNumbers(t *testing.T) {
	t.Parallel()
	repository := grepTestRepository(t)
	recorder := &repoGrepRecorder{}

	err := repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:       []string{"beta|line"},
		ExtendedRegexp: true,
		LineNumbers:    true,
	}, recorder.reporters())
	require.NoError(t, err)
	assert.Empty(t, recorder.warnings)
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "notes.md", Line: 1, Text: "alpha beta"},
		{Repo: testRepoName, Path: "notes.md", Line: 2, Text: "second: line"},
	}, recorder.matches)
}

func TestGrepReposReportsMatchesWithoutLineNumbers(t *testing.T) {
	t.Parallel()
	repository := grepTestRepository(t)
	recorder := &repoGrepRecorder{}

	err := repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:  []string{"alpha"},
		Pathspecs: []string{"notes.md"},
	}, recorder.reporters())
	require.NoError(t, err)
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "notes.md", Text: "alpha beta"},
	}, recorder.matches)
}

func TestGrepReposAppliesGitGrepFlags(t *testing.T) {
	t.Parallel()
	repository := grepTestRepository(t)

	for _, testCase := range []struct {
		name    string
		options RepoGrepOptions
		want    []RepoGrepMatch
	}{
		{
			name:    "basic regexp treats alternation literally",
			options: RepoGrepOptions{Patterns: []string{"alpha|beta"}, LineNumbers: true},
		},
		{
			name:    "extended regexp",
			options: RepoGrepOptions{Patterns: []string{"alpha|beta"}, ExtendedRegexp: true, LineNumbers: true},
			want: []RepoGrepMatch{
				{Repo: testRepoName, Path: "notes.md", Line: 1, Text: "alpha beta"},
			},
		},
		{
			name:    "fixed strings treat alternation literally",
			options: RepoGrepOptions{Patterns: []string{"alpha|beta"}, FixedStrings: true, LineNumbers: true},
		},
		{
			name:    "ignore case",
			options: RepoGrepOptions{Patterns: []string{"ALPHA"}, IgnoreCase: true, LineNumbers: true},
			want: []RepoGrepMatch{
				{Repo: testRepoName, Path: "notes.md", Line: 1, Text: "alpha beta"},
			},
		},
		{
			name:    "word regexp",
			options: RepoGrepOptions{Patterns: []string{"alph"}, WordRegexp: true, LineNumbers: true},
		},
		{
			name: "invert match",
			options: RepoGrepOptions{
				Patterns:    []string{"alpha"},
				Pathspecs:   []string{"notes.md"},
				InvertMatch: true,
				LineNumbers: true,
			},
			want: []RepoGrepMatch{
				{Repo: testRepoName, Path: "notes.md", Line: 2, Text: "second: line"},
			},
		},
		{
			name: "files with matches",
			options: RepoGrepOptions{
				Patterns:         []string{"alpha|line"},
				ExtendedRegexp:   true,
				FilesWithMatches: true,
			},
			want: []RepoGrepMatch{
				{Repo: testRepoName, Path: "notes.md"},
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := &repoGrepRecorder{}
			err := repository.runtime.GrepRepos(t.Context(), testCase.options, recorder.reporters())
			require.NoError(t, err)
			assert.Equal(t, testCase.want, recorder.matches)
		})
	}
}

func TestGrepReposMatchesAnyPattern(t *testing.T) {
	t.Parallel()
	repository := grepTestRepository(t)
	recorder := &repoGrepRecorder{}

	err := repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:    []string{"alpha", "second"},
		LineNumbers: true,
	}, recorder.reporters())
	require.NoError(t, err)
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "notes.md", Line: 1, Text: "alpha beta"},
		{Repo: testRepoName, Path: "notes.md", Line: 2, Text: "second: line"},
	}, recorder.matches)
}

func TestGrepReposRestrictsMatchesToPathspecs(t *testing.T) {
	t.Parallel()
	repository := grepTestRepository(t)

	included := &repoGrepRecorder{}
	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:  []string{"initial"},
		Pathspecs: []string{"*.md"},
	}, included.reporters()))
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "README.md", Text: "initial"},
	}, included.matches)

	excluded := &repoGrepRecorder{}
	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:  []string{"alpha"},
		Pathspecs: []string{"README.md"},
	}, excluded.reporters()))
	assert.Empty(t, excluded.matches)
}

func TestGrepReposSearchesEveryRepositoryByName(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")
	recorder := &repoGrepRecorder{}

	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns: []string{"initial"},
	}, recorder.reporters()))
	assert.Equal(t, []RepoGrepMatch{
		{Repo: "other", Path: "README.md", Text: "initial"},
		{Repo: testRepoName, Path: "README.md", Text: "initial"},
	}, recorder.matches)
}

func TestGrepReposSearchesNamedRepositoriesInOrder(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	registerAdditionalRepo(t, repository, "other")
	recorder := &repoGrepRecorder{}

	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Repos:    []string{testRepoName, "other", testRepoName},
		Patterns: []string{"initial"},
	}, recorder.reporters()))
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "README.md", Text: "initial"},
		{Repo: "other", Path: "README.md", Text: "initial"},
	}, recorder.matches)
}

func TestGrepReposSkipsRepositoryWithoutOriginHead(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	addGrepRepoWithoutOrigin(t, repository.runtime, "local")
	recorder := &repoGrepRecorder{}

	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns: []string{"initial"},
	}, recorder.reporters()))
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "README.md", Text: "initial"},
	}, recorder.matches)
	require.Len(t, recorder.warnings, 1)
	assert.Contains(t, recorder.warnings[0].Error(), `"local"`)
	assert.Contains(t, recorder.warnings[0].Error(), "origin/HEAD")
}

func TestGrepReposRejectsNamedRepositoryWithoutOriginHead(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	addGrepRepoWithoutOrigin(t, repository.runtime, "local")
	recorder := &repoGrepRecorder{}

	err := repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Repos:    []string{"local"},
		Patterns: []string{"initial"},
	}, recorder.reporters())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"local"`)
	assert.Contains(t, err.Error(), "origin/HEAD")
	assert.Empty(t, recorder.matches)
}

func TestGrepReposFetchesOnlyWhenRequested(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	pushRemoteFile(t, repository, "fresh.md", "fresh content\n")

	stale := &repoGrepRecorder{}
	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:    []string{"fresh content"},
		LineNumbers: true,
	}, stale.reporters()))
	assert.Empty(t, stale.matches)

	fetched := &repoGrepRecorder{}
	require.NoError(t, repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{
		Patterns:    []string{"fresh content"},
		LineNumbers: true,
		Fetch:       true,
	}, fetched.reporters()))
	assert.Equal(t, []RepoGrepMatch{
		{Repo: testRepoName, Path: "fresh.md", Line: 1, Text: "fresh content"},
	}, fetched.matches)
}

func TestGrepReposRequiresPattern(t *testing.T) {
	t.Parallel()
	repository := newTestRepository(t)
	recorder := &repoGrepRecorder{}

	err := repository.runtime.GrepRepos(t.Context(), RepoGrepOptions{}, recorder.reporters())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pattern")
}

func TestGrepReposRequiresRegisteredRepositories(t *testing.T) {
	t.Parallel()
	recorder := &repoGrepRecorder{}

	err := testRuntime(t).GrepRepos(t.Context(), RepoGrepOptions{
		Patterns: []string{"anything"},
	}, recorder.reporters())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no registered repositories")
}

// pushRemoteFile adds one commit to the test repository's remote without
// updating the registered bare repository.
func pushRemoteFile(t *testing.T, repository testRepository, name, contents string) {
	t.Helper()
	parent := resolvedTempDir(t)
	clonePath := filepath.Join(parent, "push")
	runGitCommand(t, parent, "clone", repository.remotePath, clonePath)
	require.NoError(t, os.WriteFile(filepath.Join(clonePath, name), []byte(contents), 0o644))
	runGitCommand(t, clonePath, "add", name)
	runGitCommand(t, clonePath, "commit", "-m", "add "+name)
	runGitCommand(t, clonePath, "push", "origin", "main")
}

// addGrepRepoWithoutOrigin registers a bare repository that has no remote, and
// so no origin/HEAD.
func addGrepRepoWithoutOrigin(t *testing.T, runtime Runtime, name string) {
	t.Helper()
	barePath := runtime.bareRepoPath(name)
	require.NoError(t, os.MkdirAll(filepath.Dir(barePath), 0o755))
	runGitCommand(t, resolvedTempDir(t), "init", "--bare", barePath)
}
