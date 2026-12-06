package timber

import (
	"cmp"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	remoteName      = "origin"
	branchRefPrefix = "refs/heads/"
	remoteRefPrefix = "refs/remotes/"
)

type referenceName string

func openRepository(runtime Runtime, path string) (*Repository, error) {
	workTreeResult, err := gitOutput(runtime, path, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("open repository: %w", err)
	}

	gitDirResult, err := gitOutput(runtime, path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("resolve Git directory: %w", err)
	}

	return &Repository{GitDir: gitDirResult.stdout, WorkTree: workTreeResult.stdout, Runtime: runtime}, nil
}

func openBareRepository(runtime Runtime, barePath string) (*Repository, error) {
	gitDirResult, err := gitOutput(runtime, barePath, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("open bare repository: %w", err)
	}

	bareResult, err := gitOutput(runtime, barePath, "rev-parse", "--is-bare-repository")
	if err != nil {
		return nil, fmt.Errorf("inspect bare repository: %w", err)
	}
	if bareResult.stdout != "true" {
		return nil, fmt.Errorf("repository at %q is not bare", barePath)
	}

	return &Repository{GitDir: gitDirResult.stdout, Runtime: runtime}, nil
}

type Repository struct {
	GitDir   string
	WorkTree string
	Runtime  Runtime
}

func (x *Repository) branchExists(branchName string) (bool, error) {
	return x.branchStillExists(branchReference(branchName))
}

func (x *Repository) branchMergedToUpstream(branchName string, branchRef referenceName, upstreamRef referenceName) (bool, error) {
	// A self-named upstream (foo tracking origin/foo) is trivially
	// contained after a push; it says nothing about landing on the
	// upstream branch, so never treat it as merged. The default branch
	// tracking itself (main tracking origin/main) is the exception: its
	// upstream is the landing branch, so containment means everything
	// local is pushed and safe to remove.
	if isSelfNamedUpstream(branchName, upstreamRef) && !x.isDefaultUpstream(upstreamRef) {
		return false, nil
	}

	// Containment (tip reachable from upstream) reports merged without
	// requiring the worktree to have merged the upstream back in.
	upstreamExists, err := x.branchStillExists(upstreamRef)
	if err != nil {
		return false, err
	}
	if !upstreamExists {
		return false, nil
	}

	_, err = x.git("merge-base", "--is-ancestor", string(branchRef), string(upstreamRef))
	if err == nil {
		return true, nil
	}

	if exitError, ok := errors.AsType[*exec.ExitError](err); ok && isSame(exitError.ExitCode(), 1) {
		return false, nil
	}

	return false, err
}

func (x *Repository) branchStillExists(branchRef referenceName) (bool, error) {
	_, err := x.git("show-ref", "--verify", "--quiet", string(branchRef))
	if err == nil {
		return true, nil
	}

	if exitError, ok := errors.AsType[*exec.ExitError](err); ok && isSame(exitError.ExitCode(), 1) {
		return false, nil
	}

	return false, err
}

func (x *Repository) commonGitDir() (string, error) {
	result, err := x.git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("resolve common git dir: %w", err)
	}
	return filepath.Clean(result.stdout), nil
}

func (x *Repository) configuredUpstreamReference(branchName string) (referenceName, error) {
	mergeRef, mergeConfigured, err := x.gitConfigValue("branch." + branchName + ".merge")
	if err != nil {
		return "", err
	}
	if !mergeConfigured {
		return "", fmt.Errorf("branch %q has no upstream branch", branchName)
	}

	remote, remoteConfigured, err := x.gitConfigValue("branch." + branchName + ".remote")
	if err != nil {
		return "", err
	}
	if !remoteConfigured || isSame(remote, ".") {
		return referenceName(mergeRef), nil
	}

	return x.mappedUpstreamReference(branchName, referenceName(mergeRef), remote)
}

// createEmptyCommit records an empty commit on branch so the branch exists and
// worktrees can attach to it.
func (x *Repository) createEmptyCommit(branchName string) error {
	// mktree reads the tree entries from stdin. No entries means the empty
	// tree, which is the only content an initial commit needs.
	tree, err := x.git("mktree")
	if err != nil {
		return fmt.Errorf("create empty tree: %w", err)
	}
	// commit-tree takes the author and committer from Git configuration, so a
	// missing identity reports Git's own guidance.
	commit, err := x.git("commit-tree", tree.stdout, "-m", initialCommitMessage)
	if err != nil {
		return fmt.Errorf("create initial commit: %w", err)
	}
	if _, err := x.git("update-ref", branchRefPrefix+branchName, commit.stdout); err != nil {
		return fmt.Errorf("record initial commit: %w", err)
	}
	return nil
}

func (x *Repository) ensureOriginRemoteTracking() error {
	hasOrigin, err := x.hasOriginRemote()
	if err != nil {
		return err
	}
	if !hasOrigin {
		return fmt.Errorf("remote %q is not configured", remoteName)
	}
	return configureBareOriginTracking(x.Runtime, x.GitDir)
}

// fetchOrigin updates the remote-tracking refs from origin. A repository
// without an origin, such as one created by `timber repo init`, has nothing
// to fetch.
func (x *Repository) fetchOrigin() error {
	hasOrigin, err := x.hasOriginRemote()
	if err != nil {
		return err
	}
	if !hasOrigin {
		return nil
	}
	if _, err := x.git("fetch", remoteName); err != nil {
		return fmt.Errorf("fetch %s: %w", remoteName, err)
	}
	return nil
}

func (x *Repository) firstExistingLocalBranch(branchNames ...string) (string, error) {
	for _, branchName := range branchNames {
		exists, err := x.branchExists(branchName)
		if err != nil {
			return "", err
		}
		if exists {
			return branchName, nil
		}
	}

	return "", nil
}

func (x *Repository) firstExistingRemoteBranch(branchNames ...string) (string, error) {
	for _, branchName := range branchNames {
		remoteBranch := remoteName + "/" + branchName
		exists, err := x.branchStillExists(referenceName(remoteRefPrefix + remoteBranch))
		if err != nil {
			return "", err
		}
		if exists {
			return remoteBranch, nil
		}
	}

	return "", nil
}

func (x Repository) git(args ...string) (gitCommandResult, error) {
	allArgs := []string{"--git-dir", x.GitDir}
	if x.WorkTree != "" {
		allArgs = append(allArgs, "--work-tree", x.WorkTree)
	}
	allArgs = append(allArgs, args...)
	directory := cmp.Or(x.WorkTree, x.GitDir)
	return gitOutput(x.Runtime, directory, allArgs...)
}

func (x *Repository) gitConfigValue(key string) (string, bool, error) {
	result, err := x.git("config", "--get", key)
	if err == nil {
		return result.stdout, true, nil
	}

	if exitError, ok := errors.AsType[*exec.ExitError](err); ok && isSame(exitError.ExitCode(), 1) {
		return "", false, nil
	}

	return "", false, fmt.Errorf("read Git config %q: %w", key, err)
}

// hasOriginRemote reports whether an origin URL is configured.
func (x *Repository) hasOriginRemote() (bool, error) {
	url, configured, err := x.gitConfigValue("remote." + remoteName + ".url")
	if err != nil {
		return false, err
	}
	return configured && !isEmpty(url), nil
}

func (x Repository) isClean() (bool, error) {
	result, err := x.git("status", "--porcelain")
	if err != nil {
		return false, err
	}

	return strings.TrimSpace(result.stdout) == "", nil
}

// isDefaultUpstream reports whether ref is the remote-tracking ref of the
// repository's default branch (for example refs/remotes/origin/main).
func (x *Repository) isDefaultUpstream(ref referenceName) bool {
	defaultBranch, err := x.remoteHeadBranch()
	if err != nil {
		return false
	}
	return string(ref) == remoteRefPrefix+defaultBranch
}

func (x *Repository) listPorcelainWorktrees() ([]porcelainWorktree, error) {
	result, err := x.git("worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}

	worktrees := make([]porcelainWorktree, 0)
	for block := range strings.SplitSeq(strings.TrimSpace(result.stdout), "\n\n") {
		worktree, ok := parsePorcelainBlock(block)
		if !ok {
			continue
		}
		worktrees = append(worktrees, worktree)
	}

	return worktrees, nil
}

func (x *Repository) localHeadBranch() (string, error) {
	result, err := x.git("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("resolve HEAD: %w", err)
	}
	// HEAD survives the deletion of its branch and then names a branch that
	// cannot start a worktree, so report only a branch that exists.
	exists, err := x.branchExists(result.stdout)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("HEAD branch %q does not exist", result.stdout)
	}
	return result.stdout, nil
}

func (x *Repository) mappedUpstreamReference(branchName string, mergeRef referenceName, remote string) (referenceName, error) {
	result, err := x.git("rev-parse", "--symbolic-full-name", branchName+"@{upstream}")
	if err != nil {
		return "", fmt.Errorf(
			"branch %q tracks %q at %q, which does not map to a known fetch refspec: %w",
			branchName,
			mergeRef,
			remote,
			err,
		)
	}

	return referenceName(result.stdout), nil
}

func (x *Repository) otherBranchesContaining(commitHash string, exclude ...referenceName) ([]referenceName, error) {
	if commitHash == "" {
		return nil, nil
	}
	result, err := x.git("for-each-ref", "--contains="+commitHash, "--format=%(refname)%00%(symref)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	var branches []referenceName
	for line := range strings.SplitSeq(result.stdout, "\n") {
		if line == "" {
			continue
		}
		refName, symref, _ := strings.Cut(line, "\x00")
		if symref != "" {
			continue
		}
		ref := referenceName(refName)
		if slices.Contains(exclude, ref) {
			continue
		}
		branches = append(branches, ref)
	}
	return branches, nil
}

// pullRequestBase derives the merge base from the branch's upstream, so every
// request names a base branch and GitHub never picks one.
func (x *Repository) pullRequestBase(branchName string, remote string) (string, error) {
	upstreamRef, err := x.upstreamReference(branchName)
	if err != nil {
		return "", fmt.Errorf("branch %q needs an upstream or --base to name the pull request base: %w", branchName, err)
	}
	remoteBranch, found := strings.CutPrefix(string(upstreamRef), remoteRefPrefix+remote+"/")
	if !found {
		return "", fmt.Errorf("branch %q tracks %s, which is not a branch on %s; use --base to name the base branch", branchName, shortReference(upstreamRef), remote)
	}
	if remoteBranch == branchName {
		return "", fmt.Errorf("branch %q tracks %s/%s, so it needs --base to name the branch it merges into", branchName, remote, remoteBranch)
	}
	return remoteBranch, nil
}

// pullRequestRemote names the remote that holds the branch's upstream, and so
// the repository the pull request belongs to. A branch with no upstream remote
// falls back to origin, which keeps --base usable on its own.
func (x *Repository) pullRequestRemote(branchName string) (string, error) {
	remote, configured, err := x.gitConfigValue("branch." + branchName + ".remote")
	if err != nil {
		return "", err
	}
	// A "." remote names a local branch, which holds no repository.
	if !configured || isEmpty(remote) || isSame(remote, ".") {
		return remoteName, nil
	}
	return remote, nil
}

func (x *Repository) remoteHeadBranch() (string, error) {
	if branch, err := x.resolvedRemoteHeadBranch(); err == nil {
		return branch, nil
	}

	// Older bare registrations may lack remote.origin.fetch; repair once and retry.
	if repairErr := x.ensureOriginRemoteTracking(); repairErr == nil {
		if branch, err := x.resolvedRemoteHeadBranch(); err == nil {
			return branch, nil
		}
	}

	// Bare clones without remote-tracking refs can still start from a local branch.
	localFallback, localErr := x.firstExistingLocalBranch("master", "main")
	if localErr != nil {
		return "", localErr
	}
	if localFallback != "" {
		return localFallback, nil
	}

	// A repository without a remote still names its default branch in HEAD.
	// `timber repo init` creates exactly that shape, and its initial branch
	// need not be named main or master.
	if headBranch, err := x.localHeadBranch(); err == nil {
		return headBranch, nil
	}

	return "", fmt.Errorf("resolve origin/HEAD: no origin/HEAD, origin/master, origin/main, or local main/master")
}

func (x *Repository) resolvedRemoteHeadBranch() (string, error) {
	result, err := x.git("symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if err == nil {
		return result.stdout, nil
	}

	fallback, fallbackErr := x.firstExistingRemoteBranch("master", "main")
	if fallbackErr != nil {
		return "", fallbackErr
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("remote head branch not found")
}

func (x *Repository) setBranchUpstream(branchName string, upstreamBranch string) error {
	// Local start points (e.g. bare-repo fallback to "main") are not valid --set-upstream-to targets.
	if !strings.Contains(upstreamBranch, "/") {
		return nil
	}
	_, err := x.git("branch", "--set-upstream-to", upstreamBranch, branchName)
	return err
}

// setLocalBranchUpstream configures branchName to track a local parent branch
// in the same repository (recording branch.<name>.remote = .).
func (x *Repository) setLocalBranchUpstream(branchName string, parentBranch string) error {
	_, err := x.git("branch", "--set-upstream-to", parentBranch, branchName)
	return err
}

func (x Repository) status() (string, error) {
	result, err := x.git("status", "-sb")
	if err != nil {
		return "", err
	}

	statusLine, _, _ := strings.Cut(result.stdout, "\n")
	return strings.TrimPrefix(statusLine, "## "), nil
}

func (x *Repository) upstreamReference(branchName string) (referenceName, error) {
	branchRef := branchReference(branchName)
	result, err := x.git("for-each-ref", "--format=%(refname)%00%(upstream)", string(branchRef))
	if err != nil {
		return "", fmt.Errorf("read branch config for %q: %w", branchName, err)
	}

	for line := range strings.SplitSeq(result.stdout, "\n") {
		refName, upstreamRef, found := strings.Cut(line, "\x00")
		if !found || !isSame(refName, string(branchRef)) {
			continue
		}
		if upstreamRef == "" {
			return x.configuredUpstreamReference(branchName)
		}

		return referenceName(upstreamRef), nil
	}

	return "", fmt.Errorf("branch %q does not exist", branchName)
}

// Resolve the selected start point, including local branches that track a remote.
// Never substitute origin when the selected upstream has no remote provenance.
func (x *Repository) upstreamRemoteURL(upstream string) (string, error) {
	result, err := x.git("rev-parse", "--verify", "--symbolic-full-name", "--end-of-options", upstream)
	if err != nil {
		return "", fmt.Errorf("resolve upstream for mise trust: %w", err)
	}
	ref := result.stdout
	if branch, local := strings.CutPrefix(ref, branchRefPrefix); local {
		tracked, err := x.upstreamReference(branch)
		if err != nil {
			return "", nil
		}
		ref = string(tracked)
	}
	if !strings.HasPrefix(ref, remoteRefPrefix) {
		return "", nil
	}
	remotes, err := x.git("remote")
	if err != nil {
		return "", err
	}
	selected := longestRemotePrefix(remotes.stdout, ref)
	if selected == "" {
		return "", nil
	}
	remoteURL, err := x.git("remote", "get-url", "--", selected)
	if err != nil {
		return "", fmt.Errorf("resolve upstream remote for mise trust: %w", err)
	}
	return remoteURL.stdout, nil
}

// defaultBranchCandidates lists the refs that can hold the default branch
// commit, most authoritative first. remoteHeadBranch names either a
// remote-tracking branch, such as origin/main, or a local branch, such as the
// HEAD branch of a repository without a remote.
func longestRemotePrefix(remotes, ref string) string {
	var selected string
	for remote := range strings.SplitSeq(remotes, "\n") {
		if remote != "" && strings.HasPrefix(ref, remoteRefPrefix+remote+"/") && isLess(len(selected), len(remote)) {
			selected = remote
		}
	}
	return selected
}

type listStatus struct {
	Upstream string
	Ahead    int
	Behind   int
}

func parsePorcelainStatus(output string) (listStatus, bool, error) {
	var status listStatus
	clean := true

	for line := range strings.SplitSeq(output, "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.upstream "):
			status.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			fields := strings.Fields(line)
			if len(fields) != 4 {
				return listStatus{}, false, fmt.Errorf("unexpected branch divergence line %q", line)
			}

			var err error
			status.Ahead, err = strconv.Atoi(strings.TrimPrefix(fields[2], "+"))
			if err != nil {
				return listStatus{}, false, fmt.Errorf("parse ahead count: %w", err)
			}
			status.Behind, err = strconv.Atoi(strings.TrimPrefix(fields[3], "-"))
			if err != nil {
				return listStatus{}, false, fmt.Errorf("parse behind count: %w", err)
			}
		case line != "" && !strings.HasPrefix(line, "# "):
			clean = false
		}
	}

	return status, clean, nil
}

func branchReference(branchName string) referenceName {
	return referenceName(branchRefPrefix + branchName)
}

func isSelfNamedUpstream(branchName string, upstreamRef referenceName) bool {
	upstream := string(upstreamRef)
	if remoteRef, found := strings.CutPrefix(upstream, remoteRefPrefix); found {
		_, trackedBranch, found := strings.Cut(remoteRef, "/")
		return found && isSame(trackedBranch, branchName)
	}
	if localBranch, found := strings.CutPrefix(upstream, branchRefPrefix); found {
		return localBranch == branchName
	}
	return shortReference(upstreamRef) == branchName
}

func shortReference(ref referenceName) string {
	refName := string(ref)
	if shortName, found := strings.CutPrefix(refName, branchRefPrefix); found {
		return shortName
	}
	if shortName, found := strings.CutPrefix(refName, remoteRefPrefix); found {
		return shortName
	}
	return refName
}
