package timber

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v91/github"
)

const enablePullRequestAutoMergeMutation = `mutation($input: EnablePullRequestAutoMergeInput!) {
  enablePullRequestAutoMerge(input: $input) {
    pullRequest {
      id
    }
  }
}`

// PullRequestMergeMethod identifies a GitHub merge strategy for auto-merge.
// A nil value lets Timber choose from the repository's allowed merge methods.
//
//sumtype:decl
type PullRequestMergeMethod interface {
	pullRequestMergeMethod()
	String() string
}

// PullRequestMergeCommit merges a pull request with a merge commit.
type PullRequestMergeCommit struct{}

func (PullRequestMergeCommit) String() string { return "merge" }

func (PullRequestMergeCommit) pullRequestMergeMethod() {}

// PullRequestSquashMerge squashes a pull request's commits into one commit.
type PullRequestSquashMerge struct{}

func (PullRequestSquashMerge) String() string { return "squash" }

func (PullRequestSquashMerge) pullRequestMergeMethod() {}

// PullRequestRebaseMerge rebases a pull request's commits onto the base branch.
type PullRequestRebaseMerge struct{}

func (PullRequestRebaseMerge) String() string { return "rebase" }

func (PullRequestRebaseMerge) pullRequestMergeMethod() {}

// PullRequestMergeMethods returns the supported auto-merge strategies in
// GitHub's default preference order.
func PullRequestMergeMethods() []PullRequestMergeMethod {
	return []PullRequestMergeMethod{
		PullRequestMergeCommit{},
		PullRequestSquashMerge{},
		PullRequestRebaseMerge{},
	}
}

// ParsePullRequestMergeMethod validates a merge strategy name and returns its
// sealed sumtype variant.
func ParsePullRequestMergeMethod(value string) (PullRequestMergeMethod, error) {
	switch value {
	case PullRequestMergeCommit{}.String():
		return PullRequestMergeCommit{}, nil
	case PullRequestSquashMerge{}.String():
		return PullRequestSquashMerge{}, nil
	case PullRequestRebaseMerge{}.String():
		return PullRequestRebaseMerge{}, nil
	default:
		return nil, fmt.Errorf("invalid merge method %q: expected merge, squash, or rebase", value)
	}
}

// PullRequestDraft holds the values one pull request creation provides.
// It is a plain description so callers do not need Timber command types.
type PullRequestDraft struct {
	// Raw is the [name[@repo]] worktree selector, empty for the current one.
	Raw string
	// Title is required; GitHub rejects a pull request without one.
	Title string
	Body  string
	// Base overrides the branch the pull request merges into. An empty value
	// uses the branch's upstream, which every request must name.
	Base  string
	Draft bool
	// AutoMerge enables GitHub auto-merge after opening the pull request.
	AutoMerge bool
	// MergeMethod overrides the auto-merge strategy. A nil value picks from the
	// repository's allowed methods.
	MergeMethod PullRequestMergeMethod
}

func (draft PullRequestDraft) validate() error {
	if strings.TrimSpace(draft.Title) == "" {
		return fmt.Errorf("a pull request needs a title")
	}
	if draft.AutoMerge && isTrue(draft.Draft) {
		return fmt.Errorf("a draft pull request cannot enable auto-merge")
	}
	if draft.MergeMethod != nil && !isTrue(draft.AutoMerge) {
		return fmt.Errorf("--merge-method requires --auto-merge")
	}
	return nil
}

// pullRequestTarget identifies the repository, branch, and commit a pull
// request would publish.
type pullRequestTarget struct {
	// remote is the remote that holds the head branch and the base repository.
	remote       string
	owner        string
	repo         string
	head         string
	base         string
	headSHA      string
	worktreePath string
}

// autoMergeMethod resolves the merge strategy when auto-merge is enabled.
// A nil draft.MergeMethod queries the repository's allowed merge strategies
// and chooses the first enabled one in merge, squash, rebase order.
func (target pullRequestTarget) autoMergeMethod(ctx context.Context, client *github.Client, draft PullRequestDraft) (PullRequestMergeMethod, error) {
	if !draft.AutoMerge {
		return nil, nil
	}
	if draft.MergeMethod != nil {
		return draft.MergeMethod, nil
	}
	repo, _, err := client.Repositories.Get(ctx, target.owner, target.repo)
	if err != nil {
		return nil, fmt.Errorf("read repository %s/%s merge settings from GitHub: %w", target.owner, target.repo, err)
	}
	return preferredMergeMethod(repo), nil
}

// createPullRequest opens the pull request on GitHub and returns its response.
func (target pullRequestTarget) createPullRequest(ctx context.Context, client *github.Client, draft PullRequestDraft) (*github.PullRequest, error) {
	request := github.CreatePullRequest{
		Title: new(draft.Title),
		Head:  target.head,
		Base:  target.base,
		Draft: new(draft.Draft),
	}
	if draft.Body != "" {
		request.Body = new(draft.Body)
	}
	pullRequest, _, err := client.PullRequests.Create(ctx, target.owner, target.repo, request)
	if err != nil {
		return nil, fmt.Errorf("create pull request from %s into %s: %w", target.head, target.base, err)
	}
	return pullRequest, nil
}

// ensurePushed makes sure GitHub has the worktree's commit on the branch before
// opening a pull request. It pushes the branch without forcing when GitHub does
// not have it yet or when GitHub's commit can be fast-forwarded to headSHA.
func (target pullRequestTarget) ensurePushed(ctx context.Context, runtime Runtime, client *github.Client) error {
	branch, response, err := client.Repositories.GetBranch(ctx, target.owner, target.repo, target.head, 0)
	if err != nil {
		if response != nil && isSame(response.StatusCode, http.StatusNotFound) {
			return target.pushBranch(ctx, runtime)
		}
		return fmt.Errorf("read branch %q from GitHub: %w", target.head, err)
	}
	remoteSHA := branch.GetCommit().GetSHA()
	if remoteSHA == target.headSHA {
		return nil
	}
	if !canFastForward(ctx, runtime, target.worktreePath, remoteSHA, target.headSHA) {
		return fmt.Errorf("branch %q is at %s on GitHub and cannot be fast-forwarded to %s",
			target.head, shortCommit(remoteSHA), shortCommit(target.headSHA))
	}
	return target.pushBranch(ctx, runtime)
}

// publish pushes the branch if needed, opens the pull request, and enables
// auto-merge when requested.
func (target pullRequestTarget) publish(ctx context.Context, runtime Runtime, client *github.Client, draft PullRequestDraft) (string, error) {
	mergeMethod, err := target.autoMergeMethod(ctx, client, draft)
	if err != nil {
		return "", err
	}
	if err := target.ensurePushed(ctx, runtime, client); err != nil {
		return "", err
	}
	pullRequest, err := target.createPullRequest(ctx, client, draft)
	if err != nil {
		return "", err
	}
	url := pullRequest.GetHTMLURL()
	if url == "" {
		return "", fmt.Errorf("GitHub created a pull request without a URL")
	}
	if err := enableAutoMergeIfRequested(ctx, client, pullRequest, url, draft, mergeMethod); err != nil {
		return "", err
	}
	return url, nil
}

// pushBranch pushes the worktree's head branch to target.remote with the git
// CLI so SSH agent, SSH configuration, and credential helpers behave like a
// manual push. It never forces and does not alter the branch's upstream.
func (target pullRequestTarget) pushBranch(ctx context.Context, runtime Runtime) error {
	ref := "refs/heads/" + target.head + ":refs/heads/" + target.head
	if _, err := gitOutputContext(ctx, runtime, target.worktreePath, "push", target.remote, ref); err != nil {
		return fmt.Errorf("push branch %q to %s: %w", target.head, target.remote, err)
	}
	return nil
}

type graphQLRequest struct {
	Query     string `json:"query"`
	Variables any    `json:"variables"`
}

type enablePullRequestAutoMergeVariables struct {
	Input enablePullRequestAutoMergeInput `json:"input"`
}

type enablePullRequestAutoMergeInput struct {
	PullRequestID string `json:"pullRequestId"`
	MergeMethod   string `json:"mergeMethod,omitzero"`
}

type graphQLError struct {
	Message string `json:"message"`
}

type enablePullRequestAutoMergeResponse struct {
	Data struct {
		EnablePullRequestAutoMerge struct {
			PullRequest struct {
				ID string `json:"id"`
			} `json:"pullRequest"`
		} `json:"enablePullRequestAutoMerge"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

func graphQLMergeMethod(method PullRequestMergeMethod) string {
	if method == nil {
		return ""
	}
	switch method.(type) {
	case PullRequestMergeCommit:
		return "MERGE"
	case PullRequestSquashMerge:
		return "SQUASH"
	case PullRequestRebaseMerge:
		return "REBASE"
	}
	return ""
}

func preferredMergeMethod(repo *github.Repository) PullRequestMergeMethod {
	switch {
	case repo.GetAllowMergeCommit():
		return PullRequestMergeCommit{}
	case repo.GetAllowSquashMerge():
		return PullRequestSquashMerge{}
	case repo.GetAllowRebaseMerge():
		return PullRequestRebaseMerge{}
	default:
		return nil
	}
}

func enableAutoMergeIfRequested(ctx context.Context, client *github.Client, pullRequest *github.PullRequest, url string, draft PullRequestDraft, mergeMethod PullRequestMergeMethod) error {
	if !draft.AutoMerge {
		return nil
	}
	if err := enablePullRequestAutoMerge(ctx, client, pullRequest, mergeMethod); err != nil {
		return fmt.Errorf("created pull request %s, but enable auto-merge: %w", url, err)
	}
	return nil
}

func enablePullRequestAutoMerge(ctx context.Context, client *github.Client, pullRequest *github.PullRequest, mergeMethod PullRequestMergeMethod) error {
	nodeID := pullRequest.GetNodeID()
	if nodeID == "" {
		return fmt.Errorf("GitHub did not return a pull request node ID")
	}
	payload := graphQLRequest{
		Query: enablePullRequestAutoMergeMutation,
		Variables: enablePullRequestAutoMergeVariables{
			Input: enablePullRequestAutoMergeInput{
				PullRequestID: nodeID,
				MergeMethod:   graphQLMergeMethod(mergeMethod),
			},
		},
	}
	request, err := client.NewRequest(ctx, http.MethodPost, "graphql", payload, acceptJSON)
	if err != nil {
		return fmt.Errorf("build auto-merge request: %w", err)
	}
	var response enablePullRequestAutoMergeResponse
	if _, err := client.Do(request, &response); err != nil {
		return err
	}
	if len(response.Errors) > 0 {
		return formatGraphQLErrors(response.Errors)
	}
	if response.Data.EnablePullRequestAutoMerge.PullRequest.ID == "" {
		return fmt.Errorf("GitHub did not confirm auto-merge")
	}
	return nil
}

func acceptJSON(request *http.Request) {
	request.Header.Set("Accept", "application/json")
}

func formatGraphQLErrors(errs []graphQLError) error {
	messages := make([]string, 0, len(errs))
	for _, entry := range errs {
		if entry.Message != "" {
			messages = append(messages, entry.Message)
		}
	}
	if len(messages) == 0 {
		return fmt.Errorf("GitHub GraphQL returned an unspecified error")
	}
	return fmt.Errorf("%s", strings.Join(messages, "; "))
}

// canFastForward reports whether baseSHA is an ancestor of headSHA in the local
// repository, meaning headSHA can fast-forward baseSHA.
func canFastForward(ctx context.Context, runtime Runtime, worktreePath, baseSHA, headSHA string) bool {
	if baseSHA == "" || isEmpty(headSHA) {
		return false
	}
	_, err := gitOutputContext(ctx, runtime, worktreePath, "merge-base", "--is-ancestor", baseSHA, headSHA)
	return err == nil
}

// localHeadCommit reads the commit the worktree has checked out.
func localHeadCommit(runtime Runtime, worktreePath string) (string, error) {
	result, err := gitOutput(runtime, worktreePath, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("read worktree commit: %w", err)
	}
	return result.stdout, nil
}

func shortCommit(sha string) string {
	if len(sha) <= 7 {
		return sha
	}
	return sha[:7]
}

// githubRepositoryFromRemoteURL reads the owner and repository from a
// github.com remote URL and rejects every other host.
func githubRepositoryFromRemoteURL(remoteURL string) (owner, repo string, err error) {
	host, repoPath, ok := remoteHostAndPath(remoteURL)
	if !ok {
		return "", "", fmt.Errorf("remote %q is not a GitHub remote; Timber creates pull requests on %s only", remoteURL, githubHost)
	}
	if !strings.EqualFold(host, githubHost) {
		return "", "", fmt.Errorf("remote host %q is not %s; Timber creates pull requests on %s only", host, githubHost, githubHost)
	}
	repoPath = strings.TrimSuffix(strings.Trim(repoPath, "/"), bareRepoSuffix)
	owner, repo, found := strings.Cut(repoPath, "/")
	if !found || isEmpty(owner) || isEmpty(repo) || strings.Contains(repo, "/") {
		return "", "", fmt.Errorf("remote %q does not name a repository as %s/<owner>/<repository>", remoteURL, githubHost)
	}
	return owner, repo, nil
}
