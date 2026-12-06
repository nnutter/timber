package timber

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// StackRebaseOptions configures `timber stack rebase`.
type StackRebaseOptions struct {
	Upstack               bool
	Downstack             bool
	NoTrunk               bool
	Remote                string
	CommitterDateIsAuthor bool
	Continue              bool
	Abort                 bool
}

func (options StackRebaseOptions) bothDirections() bool {
	if !options.Upstack {
		return false
	}
	return options.Downstack
}

func (options StackRebaseOptions) bothResumeActions() bool {
	if !options.Continue {
		return false
	}
	return options.Abort
}

func (options StackRebaseOptions) shouldFetchTrunk(startIdx int) bool {
	if startIdx != 0 {
		return false
	}
	return !options.NoTrunk
}

func (options StackRebaseOptions) shouldSkipLayer(index int) bool {
	if index != 0 {
		return false
	}
	return options.NoTrunk
}

func (options StackRebaseOptions) wantsFullStack() bool {
	if options.Upstack {
		return false
	}
	return !options.Downstack
}

type stackRebaseContext struct {
	runtime    Runtime
	repository *Repository
	trunk      string
	remote     string
	current    string
	unmerged   []StackViewBranch
	worktrees  map[string]managedWorktree
}

func stackRebase(ctx context.Context, runtime Runtime, stdin io.Reader, stdout, stderr io.Writer, options StackRebaseOptions) error {
	if err := validateStackRebaseOptions(options); err != nil {
		return err
	}
	plan, err := loadStackRebaseContext(ctx, runtime, options.Remote)
	if err != nil {
		return err
	}
	if options.Abort {
		return stackRebaseAbort(plan, stderr)
	}
	if options.Continue {
		return stackRebaseContinue(ctx, plan, stdin, stdout, stderr, options)
	}
	return stackRebaseCascade(plan, stderr, options)
}

func validateStackRebaseOptions(options StackRebaseOptions) error {
	if options.bothDirections() {
		return errors.New("--upstack and --downstack cannot be used together")
	}
	if options.bothResumeActions() {
		return errors.New("--continue and --abort cannot be used together")
	}
	return nil
}

func loadStackRebaseContext(ctx context.Context, runtime Runtime, remote string) (stackRebaseContext, error) {
	repo, repository, currentWorktree, err := resolveCurrentStackWorktree(runtime)
	if err != nil {
		return stackRebaseContext{}, err
	}
	view, inStack, err := probeStackView(ctx, runtime, currentWorktree.Path)
	if err != nil {
		return stackRebaseContext{}, err
	}
	if !inStack {
		return stackRebaseContext{}, fmt.Errorf("worktree %q is not part of a gh stack", currentWorktree.Name)
	}
	byBranch, err := stackWorktreesByBranch(runtime, repository, repo.Name)
	if err != nil {
		return stackRebaseContext{}, err
	}
	unmerged := filterUnmergedStackBranches(view.Branches)
	if len(unmerged) == 0 {
		return stackRebaseContext{}, errors.New("stack has no unmerged branches to rebase")
	}
	trunk := view.Trunk
	if trunk == "" {
		trunk, err = stackTrunkBranch(repository, unmerged[0].Name, "")
		if err != nil {
			return stackRebaseContext{}, err
		}
	}
	return stackRebaseContext{
		runtime:    runtime,
		repository: repository,
		trunk:      trunk,
		remote:     cmp.Or(remote, remoteName),
		current:    currentWorktree.branchName(),
		unmerged:   unmerged,
		worktrees:  byBranch,
	}, nil
}

func filterUnmergedStackBranches(branches []StackViewBranch) []StackViewBranch {
	var unmerged []StackViewBranch
	for _, branch := range branches {
		if !branch.IsMerged {
			unmerged = append(unmerged, branch)
		}
	}
	return unmerged
}

func stackRebaseAbort(plan stackRebaseContext, stderr io.Writer) error {
	idx, wt, found, err := findRebaseInProgress(plan)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("no rebase in progress in this stack")
	}
	if _, err := gitOutput(plan.runtime, wt.Path, "rebase", "--abort"); err != nil {
		return fmt.Errorf("abort rebase in %q (%s): %w", plan.unmerged[idx].Name, wt.Path, err)
	}
	_, err = fmt.Fprintf(stderr, "aborted rebase in %s\n", plan.unmerged[idx].Name)
	return err
}

func stackRebaseContinue(ctx context.Context, plan stackRebaseContext, stdin io.Reader, stdout, stderr io.Writer, options StackRebaseOptions) error {
	idx, wt, found, err := findRebaseInProgress(plan)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("no rebase in progress in this stack")
	}
	if err := runGitRebaseContinue(ctx, plan.runtime, wt.Path, stdin, stdout, stderr); err != nil {
		return fmt.Errorf("rebase conflict in %q (%s): resolve conflicts and run timber stack rebase --continue (or --abort): %w", plan.unmerged[idx].Name, wt.Path, err)
	}
	if _, err := fmt.Fprintf(stderr, "continued rebase in %s\n", plan.unmerged[idx].Name); err != nil {
		return err
	}
	if idx+1 >= len(plan.unmerged) {
		return nil
	}
	if err := preflightStackRebaseTargets(plan, idx+1, len(plan.unmerged)-1); err != nil {
		return err
	}
	oldBases := snapshotStackOldBases(plan, idx+1, len(plan.unmerged)-1)
	return rebaseStackRange(plan, idx+1, len(plan.unmerged)-1, oldBases, stderr, options)
}

func stackRebaseCascade(plan stackRebaseContext, stderr io.Writer, options StackRebaseOptions) error {
	startIdx, endIdx, err := stackRebaseRange(plan, options)
	if err != nil {
		return err
	}
	if err := preflightStackRebaseTargets(plan, startIdx, endIdx); err != nil {
		return err
	}
	oldBases := snapshotStackOldBases(plan, startIdx, endIdx)
	if options.shouldFetchTrunk(startIdx) {
		refspec := fmt.Sprintf("refs/heads/%s:refs/remotes/%s/%s", plan.trunk, plan.remote, plan.trunk)
		if _, err := plan.repository.git("fetch", plan.remote, refspec); err != nil {
			return fmt.Errorf("fetch %s %s: %w", plan.remote, plan.trunk, err)
		}
	}
	return rebaseStackRange(plan, startIdx, endIdx, oldBases, stderr, options)
}

func stackRebaseRange(plan stackRebaseContext, options StackRebaseOptions) (int, int, error) {
	if options.wantsFullStack() {
		return 0, len(plan.unmerged) - 1, nil
	}
	currentIdx := slices.IndexFunc(plan.unmerged, func(branch StackViewBranch) bool {
		return branch.Name == plan.current
	})
	if currentIdx < 0 {
		return 0, 0, fmt.Errorf("current branch %q is not an unmerged branch in this stack", plan.current)
	}
	if options.Upstack {
		return currentIdx, len(plan.unmerged) - 1, nil
	}
	return 0, currentIdx, nil
}

func preflightStackRebaseTargets(plan stackRebaseContext, startIdx, endIdx int) error {
	for i := startIdx; i <= endIdx; i++ {
		branch := plan.unmerged[i].Name
		wt, ok := plan.worktrees[branch]
		if !ok {
			return fmt.Errorf("stack branch %q has no managed worktree", branch)
		}
		inProgress, err := worktreeHasRebaseInProgress(plan.runtime, wt.Path)
		if err != nil {
			return err
		}
		if inProgress {
			return fmt.Errorf("worktree %q (%s) already has a rebase in progress; run timber stack rebase --continue or --abort", branch, wt.Path)
		}
		clean, err := worktreeIsClean(plan.runtime, wt.Path)
		if err != nil {
			return err
		}
		if !clean {
			return fmt.Errorf("worktree %q (%s) has uncommitted changes", branch, wt.Path)
		}
	}
	return nil
}

func rebaseStackRange(plan stackRebaseContext, startIdx, endIdx int, oldBases map[int]string, stderr io.Writer, options StackRebaseOptions) error {
	for i := startIdx; i <= endIdx; i++ {
		if options.shouldSkipLayer(i) {
			continue
		}
		if err := rebaseStackLayer(plan, i, oldBases[i], stderr, options); err != nil {
			return err
		}
	}
	return nil
}

func rebaseStackLayer(plan stackRebaseContext, index int, oldBase string, stderr io.Writer, options StackRebaseOptions) error {
	branch := plan.unmerged[index]
	wt := plan.worktrees[branch.Name]
	newParent := plan.remote + "/" + plan.trunk
	if index > 0 {
		newParent = plan.unmerged[index-1].Name
	}

	args := buildGitRebaseArgs(plan.repository, branch.Name, newParent, oldBase, options.CommitterDateIsAuthor)
	if _, err := gitOutput(plan.runtime, wt.Path, args...); err != nil {
		return fmt.Errorf("rebase %q onto %q in %s failed: resolve conflicts and run timber stack rebase --continue (or --abort): %w", branch.Name, newParent, wt.Path, err)
	}
	_, err := fmt.Fprintf(stderr, "rebased %s onto %s\n", branch.Name, newParent)
	return err
}

// snapshotStackOldBases captures each target layer's pre-rebase fork point
// before any branch in the stack is moved, so cascading rebases use --onto and
// replay only each layer's own commits instead of replaying rewritten parent
// commits.
func snapshotStackOldBases(plan stackRebaseContext, startIdx, endIdx int) map[int]string {
	bases := make(map[int]string, endIdx-startIdx+1)
	for i := startIdx; i <= endIdx; i++ {
		bases[i] = resolveLayerOldBase(plan, i)
	}
	return bases
}

func resolveLayerOldBase(plan stackRebaseContext, index int) string {
	branch := plan.unmerged[index]
	if index == 0 {
		// Always rebase the bottom layer onto <remote>/<trunk> without --onto:
		// gh stack may record a stale local trunk SHA (older than origin/<trunk>)
		// from a bare repo, and passing --onto with that SHA would replay
		// already-merged trunk commits.
		return ""
	}
	parent := plan.unmerged[index-1].Name
	if isAncestor(plan.repository, parent, branch.Name) {
		if tip, err := revParseCommit(plan.repository, parent); err == nil {
			return tip
		}
	}
	if forkPoint, err := mergeBaseForkPoint(plan.repository, parent, branch.Name); err == nil {
		return forkPoint
	}
	mergeBase, mergeBaseErr := mergeBaseCommit(plan.repository, parent, branch.Name)
	if isNewerBaseThanMergeBase(plan.repository, branch.Base, branch.Name, mergeBase, mergeBaseErr) {
		return branch.Base
	}
	if mergeBaseErr == nil {
		return mergeBase
	}
	return ""
}

func isNewerBaseThanMergeBase(repository *Repository, base, branch, mergeBase string, mergeBaseErr error) bool {
	if !isCommitBaseAncestor(repository, base, branch) {
		return false
	}
	if mergeBaseErr != nil {
		return true
	}
	return !isAncestor(repository, base, mergeBase)
}

func isCommitBaseAncestor(repository *Repository, base, branch string) bool {
	if isEmpty(base) {
		return false
	}
	if !isHexCommitHash(base) {
		return false
	}
	return isAncestor(repository, base, branch)
}

func isHexCommitHash(value string) bool {
	if len(value) < 7 {
		return false
	}
	for i := range len(value) {
		if !isHexDigit(value[i]) {
			return false
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return strings.IndexByte("0123456789abcdefABCDEF", c) >= 0
}

func revParseCommit(repository *Repository, ref string) (string, error) {
	result, err := repository.git("rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.stdout), nil
}

func mergeBaseForkPoint(repository *Repository, parent, child string) (string, error) {
	result, err := repository.git("merge-base", "--fork-point", parent, child)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.stdout), nil
}

func mergeBaseCommit(repository *Repository, parent, child string) (string, error) {
	result, err := repository.git("merge-base", parent, child)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.stdout), nil
}

func buildGitRebaseArgs(repository *Repository, branchName, newParent, oldBase string, preserveDates bool) []string {
	args := []string{"rebase"}
	if preserveDates {
		args = append(args, "--committer-date-is-author-date")
	}
	if !isEmpty(oldBase) && isAncestor(repository, oldBase, branchName) {
		args = append(args, "--onto", newParent, oldBase)
		return args
	}
	args = append(args, newParent)
	return args
}

func isAncestor(repository *Repository, ancestor, descendant string) bool {
	_, err := repository.git("merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

func findRebaseInProgress(plan stackRebaseContext) (int, managedWorktree, bool, error) {
	for i, branch := range plan.unmerged {
		wt, ok := plan.worktrees[branch.Name]
		if !ok {
			continue
		}
		inProgress, err := worktreeHasRebaseInProgress(plan.runtime, wt.Path)
		if err != nil {
			return 0, managedWorktree{}, false, err
		}
		if inProgress {
			return i, wt, true, nil
		}
	}
	return 0, managedWorktree{}, false, nil
}

func worktreeHasRebaseInProgress(runtime Runtime, worktreePath string) (bool, error) {
	_, active, err := rebaseInProgressBranch(runtime, worktreePath)
	return active, err
}

func resolveCurrentStackWorktree(runtime Runtime) (registeredRepo, *Repository, managedWorktree, error) {
	repo, repository, wt, err := resolveCurrentManagedWorktree(runtime)
	if err == nil {
		return repo, repository, wt, nil
	}
	// A worktree paused on a rebase conflict has a detached HEAD, so recover
	// its branch name from Git's rebase metadata when possible.
	selection := repoSelection{runtime: runtime}
	repo, repository, repoErr := selection.tryResolveCurrent()
	if repoErr != nil {
		return registeredRepo{}, nil, managedWorktree{}, err
	}
	currentRepo, openErr := openRepository(runtime, runtime.CurrentDirectory)
	if openErr != nil {
		return registeredRepo{}, nil, managedWorktree{}, err
	}
	branch, active, rebaseErr := rebaseInProgressBranch(runtime, currentRepo.WorkTree)
	if !hasNamedActiveRebase(branch, active, rebaseErr) {
		return registeredRepo{}, nil, managedWorktree{}, err
	}
	return repo, repository, managedWorktree{
		Repo:            repo.Name,
		Name:            branch,
		Path:            currentRepo.WorkTree,
		BranchReference: branchReference(branch),
	}, nil
}

func stackWorktreesByBranch(runtime Runtime, repository *Repository, repoName string) (map[string]managedWorktree, error) {
	worktrees, err := runtime.managedWorktreesFromRepository(repository, repoName)
	if err != nil {
		return nil, err
	}
	byBranch := make(map[string]managedWorktree, len(worktrees))
	for _, wt := range worktrees {
		byBranch[wt.branchName()] = wt
	}
	porcelain, err := repository.listPorcelainWorktrees()
	if err != nil {
		return nil, err
	}
	for _, wt := range porcelain {
		if wt.branchName() != "" {
			continue
		}
		branch, active, err := rebaseInProgressBranch(runtime, wt.Path)
		if !hasNamedActiveRebase(branch, active, err) {
			continue
		}
		byBranch[branch] = managedWorktree{
			Repo:            repoName,
			Name:            branch,
			Path:            wt.Path,
			BranchReference: branchReference(branch),
		}
	}
	return byBranch, nil
}

func hasNamedActiveRebase(branch string, active bool, err error) bool {
	if err != nil {
		return false
	}
	if !active {
		return false
	}
	return !isEmpty(branch)
}

func rebaseInProgressBranch(runtime Runtime, worktreePath string) (string, bool, error) {
	result, err := gitOutput(runtime, worktreePath, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", false, fmt.Errorf("inspect git dir for %s: %w", worktreePath, err)
	}
	gitDir := strings.TrimSpace(result.stdout)
	for _, marker := range []string{"rebase-merge", "rebase-apply"} {
		markerDir := filepath.Join(gitDir, marker)
		if _, err := os.Stat(markerDir); err != nil {
			continue
		}
		headNameBytes, readErr := os.ReadFile(filepath.Join(markerDir, "head-name"))
		if readErr != nil {
			return "", true, nil
		}
		headName := strings.TrimSpace(string(headNameBytes))
		return strings.TrimPrefix(headName, branchRefPrefix), true, nil
	}
	return "", false, nil
}

func worktreeIsClean(runtime Runtime, worktreePath string) (bool, error) {
	result, err := gitOutput(runtime, worktreePath, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("check status of %s: %w", worktreePath, err)
	}
	return strings.TrimSpace(result.stdout) == "", nil
}

func runGitRebaseContinue(ctx context.Context, runtime Runtime, worktreePath string, stdin io.Reader, stdout, stderr io.Writer) error {
	command := runtime.command(ctx, "git", "rebase", "--continue")
	command.Dir = worktreePath
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}
