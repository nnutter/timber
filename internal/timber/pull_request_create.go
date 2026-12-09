package timber

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v91/github"
)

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
}

func (draft PullRequestDraft) validate() error {
	if strings.TrimSpace(draft.Title) == "" {
		return fmt.Errorf("a pull request needs a title")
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
