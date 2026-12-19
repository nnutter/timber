package timber

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const pullRequestBranch = "feature/pull"

// fakeGitHub records the requests a pull request creation makes.
type fakeGitHub struct {
	mu       sync.Mutex
	requests []recordedRequest
	handlers map[string]http.HandlerFunc
}

func (x *fakeGitHub) recorded() []recordedRequest {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]recordedRequest(nil), x.requests...)
}

// replaceHandler overrides one endpoint for a test.
func (x *fakeGitHub) replaceHandler(key string, handler http.HandlerFunc) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.handlers[key] = handler
}

func (x *fakeGitHub) serve(writer http.ResponseWriter, request *http.Request) {
	recorded := recordedRequest{method: request.Method, path: request.URL.Path, auth: request.Header.Get("Authorization")}
	if request.Body != nil {
		_ = json.NewDecoder(request.Body).Decode(&recorded.body)
	}

	x.mu.Lock()
	x.requests = append(x.requests, recorded)
	handler := x.handlers[request.Method+" "+request.URL.Path]
	x.mu.Unlock()

	if handler == nil {
		http.Error(writer, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	handler(writer, request)
}

type recordedRequest struct {
	method string
	path   string
	auth   string
	body   map[string]any
}

func newFakeGitHub(t *testing.T) (*fakeGitHub, *httptest.Server) {
	t.Helper()
	github := &fakeGitHub{
		handlers: map[string]http.HandlerFunc{
			"GET /repos/owner/timber/branches/feature/pull": branchHandler(""),
			"POST /repos/owner/timber/pulls":                createdPullRequestHandler("https://github.com/owner/timber/pull/7"),
		},
	}
	server := httptest.NewServer(http.HandlerFunc(github.serve))
	t.Cleanup(server.Close)
	return github, server
}

// branchHandler answers a branch lookup with sha. An empty sha reports a
// branch GitHub does not have.
func branchHandler(sha string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		if sha == "" {
			http.Error(writer, `{"message":"Branch not found"}`, http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(writer, `{"name":"`+pullRequestBranch+`","commit":{"sha":"`+sha+`"}}`)
	}
}

func createdPullRequestHandler(url string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(writer, `{"number":7,"node_id":"PR_kwDO1234","html_url":"`+url+`"}`)
	}
}

func repositoryMergeSettingsHandler(body string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, body)
	}
}

func enableAutoMergeHandler(nodeID string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, `{"data":{"enablePullRequestAutoMerge":{"pullRequest":{"id":"`+nodeID+`"}}}}`)
	}
}

// preparePullRequestRepository creates a worktree whose origin claims to be a
// GitHub repository, and points the runtime at a fake GitHub API.
func preparePullRequestRepository(t *testing.T) (testRepository, Runtime, *fakeGitHub) {
	t.Helper()

	repository := newTestRepository(t)
	path, err := repository.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, pullRequestBranch), "", false, "", testCreateReporters())
	require.NoError(t, err)
	assert.Equal(t, repository.worktreePath(pullRequestBranch), path)

	runGitCommand(t, repository.barePath, "remote", "set-url", remoteName, "git@github.com:owner/timber.git")
	runGitCommand(t, repository.barePath, "remote", "set-url", "--push", remoteName, repository.remotePath)

	github, server := newFakeGitHub(t)
	runtime := repository.runtime
	runtime.Environment = replaceTestEnvironment(runtime.Environment, "GH_TOKEN=test-token")
	runtime.GitHubAPIBaseURL = server.URL + "/"
	return repository, runtime, github
}

// useForkUpstream points the pull request branch at a second remote, as a
// GitHub fork workflow does, and returns the local bare push target for fork.
func useForkUpstream(t *testing.T, repository testRepository) string {
	t.Helper()

	forkRemotePath := filepath.Join(resolvedTempDir(t), "fork.git")
	require.NoError(t, os.CopyFS(forkRemotePath, os.DirFS(repository.remotePath)))

	runGitCommand(t, repository.barePath, "remote", "add", "fork", "git@github.com:contributor/timber.git")
	runGitCommand(t, repository.barePath, "remote", "set-url", "--push", "fork", forkRemotePath)
	mainSHA := strings.TrimSpace(runGitCommand(t, repository.barePath, "rev-parse", "main"))
	runGitCommand(t, repository.barePath, "update-ref", "refs/remotes/fork/main", mainSHA)
	runGitCommand(t, repository.worktreePath(pullRequestBranch), "branch", "--set-upstream-to", "fork/main", pullRequestBranch)
	return forkRemotePath
}

func remoteBranchExists(t *testing.T, remotePath, branch string) bool {
	t.Helper()

	out := strings.TrimSpace(runGitCommand(t, remotePath, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch))
	return out != ""
}

func remoteBranchSHA(t *testing.T, remotePath, branch string) string {
	t.Helper()

	return strings.TrimSpace(runGitCommand(t, remotePath, "rev-parse", "refs/heads/"+branch))
}

func commitEmpty(t *testing.T, worktreePath, message string) string {
	t.Helper()

	runGitCommand(t, worktreePath, "commit", "--allow-empty", "-m", message)
	return strings.TrimSpace(runGitCommand(t, worktreePath, "rev-parse", "HEAD"))
}

// pullRequestUpstream reports the upstream a worktree branch tracks, as
// "<remote>/<branch>".
func pullRequestUpstream(t *testing.T, repository testRepository) string {
	t.Helper()

	upstream := runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "--abbrev-ref", pullRequestBranch+"@{upstream}")
	return strings.TrimSpace(upstream)
}

func TestCreatePullRequestCreatesOnGitHub(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
	github.replaceHandler("GET /repos/owner/timber/branches/feature/pull", branchHandler(headSHA))

	url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
		Body:  "Timber can now open pull requests.",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/owner/timber/pull/7", url)
	// The command reads the upstream, so it must leave it in place.
	assert.Equal(t, "origin/main", pullRequestUpstream(t, repository))
	// GitHub already had headSHA, so no push was needed.
	assert.False(t, remoteBranchExists(t, repository.remotePath, pullRequestBranch))

	requests := github.recorded()
	require.Len(t, requests, 2)
	for _, request := range requests {
		assert.Equal(t, "Bearer test-token", request.auth)
	}
	assert.Equal(t, "GET /repos/owner/timber/branches/feature/pull", requests[0].method+" "+requests[0].path)

	created := requests[1]
	assert.Equal(t, "POST /repos/owner/timber/pulls", created.method+" "+created.path)
	assert.Equal(t, map[string]any{
		"title": "Add a pull request command",
		"head":  pullRequestBranch,
		"base":  "main",
		"body":  "Timber can now open pull requests.",
		"draft": false,
	}, created.body)
}

func TestCreatePullRequestPushesUnpushedBranch(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	headSHA := commitEmpty(t, repository.worktreePath(pullRequestBranch), "Add feature")

	url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/owner/timber/pull/7", url)
	assert.Equal(t, headSHA, remoteBranchSHA(t, repository.remotePath, pullRequestBranch))
	assert.Equal(t, "origin/main", pullRequestUpstream(t, repository))

	requests := github.recorded()
	require.Len(t, requests, 2)
	assert.Equal(t, "POST /repos/owner/timber/pulls", requests[1].method+" "+requests[1].path)
}

func TestCreatePullRequestFastForwardsBehindBranchOnGitHub(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	worktreePath := repository.worktreePath(pullRequestBranch)
	oldSHA := commitEmpty(t, worktreePath, "First commit")
	runGitCommand(t, worktreePath, "push", remoteName, "refs/heads/"+pullRequestBranch+":refs/heads/"+pullRequestBranch)
	github.replaceHandler("GET /repos/owner/timber/branches/"+pullRequestBranch, branchHandler(oldSHA))

	headSHA := commitEmpty(t, worktreePath, "Second commit")

	url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/owner/timber/pull/7", url)
	assert.Equal(t, headSHA, remoteBranchSHA(t, repository.remotePath, pullRequestBranch))
	assert.Equal(t, "origin/main", pullRequestUpstream(t, repository))

	requests := github.recorded()
	require.Len(t, requests, 2)
	assert.Equal(t, "POST /repos/owner/timber/pulls", requests[1].method+" "+requests[1].path)
}

func TestCreatePullRequestRejectsNonFastForwardBranch(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	github.replaceHandler("GET /repos/owner/timber/branches/feature/pull", branchHandler("0000000000000000000000000000000000000000"))

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is at 0000000 on GitHub")
	assert.Contains(t, err.Error(), "cannot be fast-forwarded")
	assert.Contains(t, err.Error(), strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "--short", "HEAD")))
	assert.False(t, remoteBranchExists(t, repository.remotePath, pullRequestBranch))
	assert.Len(t, github.recorded(), 1)
}

func TestCreatePullRequestRejectsNonFastForwardPush(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	worktreePath := repository.worktreePath(pullRequestBranch)

	// Push one commit to the remote, then rewrite the local branch so the remote
	// rejects a non-force push even though GitHub's lookup returned 404.
	remoteSHA := commitEmpty(t, worktreePath, "Remote commit")
	runGitCommand(t, worktreePath, "push", remoteName, "refs/heads/"+pullRequestBranch+":refs/heads/"+pullRequestBranch)
	runGitCommand(t, worktreePath, "commit", "--amend", "--allow-empty", "-m", "Diverged local commit")

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "push branch")
	assert.Equal(t, remoteSHA, remoteBranchSHA(t, repository.remotePath, pullRequestBranch))
	assert.Len(t, github.recorded(), 1)
}

func TestCreatePullRequestRejectsNonGitHubRemote(t *testing.T) {
	repository, runtime, _ := preparePullRequestRepository(t)
	runGitCommand(t, repository.barePath, "remote", "set-url", remoteName, "git@gitlab.com:owner/timber.git")

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `remote host "gitlab.com" is not github.com`)
}

func TestCreatePullRequestRequiresBaseWithoutRemoteUpstream(t *testing.T) {
	repository, runtime, _ := preparePullRequestRepository(t)
	runGitCommand(t, repository.worktreePath(pullRequestBranch), "branch", "--unset-upstream")

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--base")
}

func TestCreatePullRequestUsesExplicitBase(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
	github.replaceHandler("GET /repos/owner/timber/branches/feature/pull", branchHandler(headSHA))

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
		Base:  "develop",
	})
	require.NoError(t, err)

	requests := github.recorded()
	require.Len(t, requests, 2)
	assert.Equal(t, "develop", requests[1].body["base"])
}

func TestCreatePullRequestRequiresBaseForSelfTrackingBranch(t *testing.T) {
	repository, runtime, _ := preparePullRequestRepository(t)
	// A self-named upstream names no separate base branch, and Timber must not
	// let GitHub choose one.
	runGitCommand(t, repository.worktreePath(pullRequestBranch), "config", "branch."+pullRequestBranch+".remote", remoteName)
	runGitCommand(t, repository.worktreePath(pullRequestBranch), "config", "branch."+pullRequestBranch+".merge", "refs/heads/"+pullRequestBranch)

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--base")
}

func TestCreatePullRequestResolvesRepositoryWithoutUpstream(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
	runGitCommand(t, repository.worktreePath(pullRequestBranch), "branch", "--unset-upstream")
	github.replaceHandler("GET /repos/owner/timber/branches/"+pullRequestBranch, branchHandler(headSHA))

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
		Base:  "develop",
	})
	require.NoError(t, err)

	requests := github.recorded()
	require.Len(t, requests, 2)
	created := requests[1]
	assert.Equal(t, "POST /repos/owner/timber/pulls", created.method+" "+created.path)
	assert.Equal(t, "develop", created.body["base"])
}

func TestCreatePullRequestUsesUpstreamRemoteRepository(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
	useForkUpstream(t, repository)
	github.replaceHandler("GET /repos/contributor/timber/branches/"+pullRequestBranch, branchHandler(headSHA))
	github.replaceHandler("POST /repos/contributor/timber/pulls", createdPullRequestHandler("https://github.com/contributor/timber/pull/9"))

	url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/contributor/timber/pull/9", url)

	requests := github.recorded()
	require.Len(t, requests, 2)
	created := requests[1]
	assert.Equal(t, "POST /repos/contributor/timber/pulls", created.method+" "+created.path)
	assert.Equal(t, "main", created.body["base"])
}

func TestCreatePullRequestPushesToUpstreamRemote(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	forkRemotePath := useForkUpstream(t, repository)
	headSHA := commitEmpty(t, repository.worktreePath(pullRequestBranch), "Fork commit")
	github.replaceHandler("POST /repos/contributor/timber/pulls", createdPullRequestHandler("https://github.com/contributor/timber/pull/9"))

	url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:   at(testRepoName, pullRequestBranch),
		Title: "Add a pull request command",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/contributor/timber/pull/9", url)
	assert.Equal(t, headSHA, remoteBranchSHA(t, forkRemotePath, pullRequestBranch))
	assert.False(t, remoteBranchExists(t, repository.remotePath, pullRequestBranch))
}

func TestCreatePullRequestRequiresTitle(t *testing.T) {
	_, runtime, _ := preparePullRequestRepository(t)

	_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw: at(testRepoName, pullRequestBranch),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "needs a title")
}

func TestCreatePullRequestEnablesAutoMergeFromRepositorySettings(t *testing.T) {
	for _, test := range []struct {
		name          string
		repoPayload   string
		expectedInput map[string]any
	}{
		{
			name:        "prefers merge commit when allowed",
			repoPayload: `{"allow_merge_commit":true,"allow_squash_merge":true,"allow_rebase_merge":true}`,
			expectedInput: map[string]any{
				"pullRequestId": "PR_kwDO1234",
				"mergeMethod":   "MERGE",
			},
		},
		{
			name:        "falls back to squash when merge commits are disabled",
			repoPayload: `{"allow_merge_commit":false,"allow_squash_merge":true,"allow_rebase_merge":true}`,
			expectedInput: map[string]any{
				"pullRequestId": "PR_kwDO1234",
				"mergeMethod":   "SQUASH",
			},
		},
		{
			name:        "falls back to rebase when only rebase is allowed",
			repoPayload: `{"allow_merge_commit":false,"allow_squash_merge":false,"allow_rebase_merge":true}`,
			expectedInput: map[string]any{
				"pullRequestId": "PR_kwDO1234",
				"mergeMethod":   "REBASE",
			},
		},
		{
			name:        "omits mergeMethod when repository omits merge settings",
			repoPayload: `{}`,
			expectedInput: map[string]any{
				"pullRequestId": "PR_kwDO1234",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository, runtime, github := preparePullRequestRepository(t)
			headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
			github.replaceHandler("GET /repos/owner/timber/branches/"+pullRequestBranch, branchHandler(headSHA))
			github.replaceHandler("GET /repos/owner/timber", repositoryMergeSettingsHandler(test.repoPayload))
			github.replaceHandler("POST /graphql", enableAutoMergeHandler("PR_kwDO1234"))

			url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
				Raw:       at(testRepoName, pullRequestBranch),
				Title:     "Add auto-merge support",
				AutoMerge: true,
			})
			require.NoError(t, err)
			assert.Equal(t, "https://github.com/owner/timber/pull/7", url)

			requests := github.recorded()
			require.Len(t, requests, 4)
			assert.Equal(t, "GET /repos/owner/timber", requests[0].method+" "+requests[0].path)
			assert.Equal(t, "GET /repos/owner/timber/branches/"+pullRequestBranch, requests[1].method+" "+requests[1].path)
			assert.Equal(t, "POST /repos/owner/timber/pulls", requests[2].method+" "+requests[2].path)

			mutation := requests[3]
			assert.Equal(t, "POST /graphql", mutation.method+" "+mutation.path)
			assert.Equal(t, "Bearer test-token", mutation.auth)
			assert.Contains(t, mutation.body["query"], "enablePullRequestAutoMerge")
			assert.Equal(t, map[string]any{"input": test.expectedInput}, mutation.body["variables"])
		})
	}
}

func TestCreatePullRequestEnablesAutoMergeWithExplicitMethod(t *testing.T) {
	repository, runtime, github := preparePullRequestRepository(t)
	headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
	github.replaceHandler("GET /repos/owner/timber/branches/"+pullRequestBranch, branchHandler(headSHA))
	github.replaceHandler("POST /graphql", enableAutoMergeHandler("PR_kwDO1234"))

	url, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
		Raw:         at(testRepoName, pullRequestBranch),
		Title:       "Add auto-merge support",
		AutoMerge:   true,
		MergeMethod: PullRequestSquashMerge{},
	})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/owner/timber/pull/7", url)

	requests := github.recorded()
	require.Len(t, requests, 3)
	assert.Equal(t, "GET /repos/owner/timber/branches/"+pullRequestBranch, requests[0].method+" "+requests[0].path)
	assert.Equal(t, "POST /repos/owner/timber/pulls", requests[1].method+" "+requests[1].path)
	assert.Equal(t, "POST /graphql", requests[2].method+" "+requests[2].path)
	assert.Equal(t, map[string]any{
		"input": map[string]any{
			"pullRequestId": "PR_kwDO1234",
			"mergeMethod":   "SQUASH",
		},
	}, requests[2].body["variables"])
}

func TestCreatePullRequestRejectsInvalidAutoMergeOptions(t *testing.T) {
	for _, test := range []struct {
		name        string
		draft       PullRequestDraft
		errContains string
	}{
		{
			name: "draft with auto-merge",
			draft: PullRequestDraft{
				Raw:       at(testRepoName, pullRequestBranch),
				Title:     "Add auto-merge support",
				Draft:     true,
				AutoMerge: true,
			},
			errContains: "draft",
		},
		{
			name: "merge method without auto-merge",
			draft: PullRequestDraft{
				Raw:         at(testRepoName, pullRequestBranch),
				Title:       "Add auto-merge support",
				MergeMethod: PullRequestSquashMerge{},
			},
			errContains: "--auto-merge",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, runtime, github := preparePullRequestRepository(t)

			_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), test.draft)
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.errContains)
			assert.Empty(t, github.recorded())
		})
	}
}

func TestCreatePullRequestReportsURLWhenAutoMergeFails(t *testing.T) {
	for _, test := range []struct {
		name           string
		pullsHandler   http.HandlerFunc
		graphqlHandler http.HandlerFunc
		errContains    string
	}{
		{
			name:         "GraphQL error",
			pullsHandler: createdPullRequestHandler("https://github.com/owner/timber/pull/7"),
			graphqlHandler: func(writer http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(writer, `{"errors":[{"message":"Auto merge is not allowed for this repository"}]}`)
			},
			errContains: "Auto merge is not allowed for this repository",
		},
		{
			name: "missing node ID",
			pullsHandler: func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(writer, `{"number":7,"html_url":"https://github.com/owner/timber/pull/7"}`)
			},
			errContains: "node ID",
		},
		{
			name:         "missing confirmation in GraphQL response",
			pullsHandler: createdPullRequestHandler("https://github.com/owner/timber/pull/7"),
			graphqlHandler: func(writer http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(writer, `{"data":{"enablePullRequestAutoMerge":{"pullRequest":{"id":""}}}}`)
			},
			errContains: "did not confirm auto-merge",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository, runtime, github := preparePullRequestRepository(t)
			headSHA := strings.TrimSpace(runGitCommand(t, repository.worktreePath(pullRequestBranch), "rev-parse", "HEAD"))
			github.replaceHandler("GET /repos/owner/timber/branches/"+pullRequestBranch, branchHandler(headSHA))
			github.replaceHandler("POST /repos/owner/timber/pulls", test.pullsHandler)
			if test.graphqlHandler != nil {
				github.replaceHandler("POST /graphql", test.graphqlHandler)
			}

			_, err := runtime.CreatePullRequest(t.Context(), strings.NewReader(""), PullRequestDraft{
				Raw:         at(testRepoName, pullRequestBranch),
				Title:       "Add auto-merge support",
				AutoMerge:   true,
				MergeMethod: PullRequestRebaseMerge{},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "https://github.com/owner/timber/pull/7")
			assert.Contains(t, err.Error(), test.errContains)
		})
	}
}

func TestParsePullRequestMergeMethod(t *testing.T) {
	for _, test := range []struct {
		input    string
		expected PullRequestMergeMethod
	}{
		{input: "merge", expected: PullRequestMergeCommit{}},
		{input: "squash", expected: PullRequestSquashMerge{}},
		{input: "rebase", expected: PullRequestRebaseMerge{}},
	} {
		t.Run(test.input, func(t *testing.T) {
			method, err := ParsePullRequestMergeMethod(test.input)
			require.NoError(t, err)
			assert.Equal(t, test.expected, method)
		})
	}

	for _, input := range []string{"", "fast-forward", "MERGE"} {
		t.Run("rejects_"+input, func(t *testing.T) {
			_, err := ParsePullRequestMergeMethod(input)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid merge method")
		})
	}
}

func TestGitHubRepositoryFromRemoteURL(t *testing.T) {
	for _, test := range []struct {
		remote string
		owner  string
		repo   string
	}{
		{remote: "git@github.com:owner/timber.git", owner: "owner", repo: "timber"},
		{remote: "https://github.com/owner/timber.git", owner: "owner", repo: "timber"},
		{remote: "https://github.com/owner/timber", owner: "owner", repo: "timber"},
		{remote: "ssh://git@github.com/owner/timber.git", owner: "owner", repo: "timber"},
	} {
		t.Run(test.remote, func(t *testing.T) {
			owner, repo, err := githubRepositoryFromRemoteURL(test.remote)
			require.NoError(t, err)
			assert.Equal(t, test.owner, owner)
			assert.Equal(t, test.repo, repo)
		})
	}

	for _, remote := range []string{
		"git@gitlab.com:owner/timber.git",
		"/tmp/remote.git",
		"git@github.com:owner/timber/extra.git",
	} {
		t.Run(remote, func(t *testing.T) {
			_, _, err := githubRepositoryFromRemoteURL(remote)
			require.Error(t, err)
		})
	}
}
