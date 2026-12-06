package timber

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// StackInitOptions configures `timber stack init`.
type StackInitOptions struct {
	// Base overrides the trunk branch passed to `gh stack init --base`.
	// When empty, Timber derives it from the first branch's remote upstream
	// or the repository's default branch.
	Base string
}

func stackInit(ctx context.Context, runtime Runtime, input io.Reader, output io.Writer, rawArgs []string, options StackInitOptions, reporters CreateReporters) (string, error) {
	if err := validateCreateReporters(reporters); err != nil {
		return "", err
	}
	if len(rawArgs) == 0 {
		return stackInitCurrent(ctx, runtime, options)
	}
	return stackInitNamed(ctx, runtime, input, output, rawArgs, options, reporters)
}

func stackInitCurrent(ctx context.Context, runtime Runtime, options StackInitOptions) (string, error) {
	_, repository, worktree, err := resolveCurrentManagedWorktree(runtime)
	if err != nil {
		return "", err
	}
	branch := worktree.branchName()
	base, err := stackTrunkBranch(repository, branch, options.Base)
	if err != nil {
		return "", err
	}
	if _, err := runGhStack(ctx, runtime, worktree.Path, "init", "--base", base, branch); err != nil {
		return "", err
	}
	return worktree.Path, nil
}

func stackInitNamed(ctx context.Context, runtime Runtime, input io.Reader, output io.Writer, rawArgs []string, options StackInitOptions, reporters CreateReporters) (string, error) {
	repo, repository, branches, err := resolveStackInitBranches(runtime, input, rawArgs)
	if err != nil {
		return "", err
	}
	base, err := stackTrunkBranch(repository, branches[0], options.Base)
	if err != nil {
		return "", err
	}

	paths, created, err := ensureStackInitWorktrees(ctx, runtime, input, output, repo.Name, repository, branches, options.Base, reporters)
	if err != nil {
		rollbackCreatedWorktrees(repository, created)
		return "", err
	}

	initArgs := make([]string, 0, 3+len(branches))
	initArgs = append(initArgs, "init", "--base", base)
	initArgs = append(initArgs, branches...)
	if _, err := runGhStack(ctx, runtime, paths[0], initArgs...); err != nil {
		rollbackCreatedWorktrees(repository, created)
		return "", err
	}
	return paths[len(paths)-1], nil
}

func resolveStackInitBranches(runtime Runtime, input io.Reader, rawArgs []string) (registeredRepo, *Repository, []string, error) {
	qualifiedFirst, err := parseStackInitArgs(runtime, rawArgs)
	if err != nil {
		return registeredRepo{}, nil, nil, err
	}
	selection := repoSelection{runtime: runtime, RepoName: qualifiedFirst.Repo}
	repo, repository, err := selection.resolve(input)
	if err != nil {
		return registeredRepo{}, nil, nil, err
	}
	firstBranch := qualifiedFirst.Name
	if firstBranch == "" {
		firstBranch, err = runtime.resolveCreateWorktreeName(repository, repo.Name, "")
		if err != nil {
			return registeredRepo{}, nil, nil, err
		}
	}
	branches := make([]string, 0, len(rawArgs))
	branches = append(branches, firstBranch)
	branches = append(branches, rawArgs[1:]...)
	if err := rejectDuplicateBranches(branches); err != nil {
		return registeredRepo{}, nil, nil, err
	}
	return repo, repository, branches, nil
}

func parseStackInitArgs(runtime Runtime, rawArgs []string) (qualifiedName, error) {
	qualifiedFirst, err := runtime.parseQualifiedName(rawArgs[0])
	if err != nil {
		return qualifiedName{}, err
	}
	if err := ValidateWorktreeName(qualifiedFirst.Name); err != nil {
		return qualifiedName{}, err
	}
	for _, extra := range rawArgs[1:] {
		if err := validateAdditionalStackBranch(extra); err != nil {
			return qualifiedName{}, err
		}
	}
	return qualifiedFirst, nil
}

func validateAdditionalStackBranch(name string) error {
	if strings.Contains(name, "@") {
		return fmt.Errorf("additional stack branch %q must not include @<repo>", name)
	}
	if name == "" {
		return errors.New("stack branch name must not be empty")
	}
	return ValidateWorktreeName(name)
}

func rejectDuplicateBranches(branches []string) error {
	seen := make(map[string]struct{}, len(branches))
	for _, branch := range branches {
		if _, duplicate := seen[branch]; duplicate {
			return fmt.Errorf("duplicate stack branch %q", branch)
		}
		seen[branch] = struct{}{}
	}
	return nil
}

func ensureStackInitWorktrees(ctx context.Context, runtime Runtime, input io.Reader, output io.Writer, repoName string, repository *Repository, branches []string, explicitBase string, reporters CreateReporters) ([]string, []createdWorktree, error) {
	existingWorktrees, err := runtime.managedWorktreesFromRepository(repository, repoName)
	if err != nil {
		return nil, nil, err
	}
	var created []createdWorktree
	paths := make([]string, 0, len(branches))
	for i := range branches {
		path, item, wasCreated, err := ensureStackLayerWorktree(ctx, runtime, input, output, repoName, repository, existingWorktrees, branches, i, explicitBase, reporters)
		if err != nil {
			return nil, created, err
		}
		if wasCreated {
			created = append(created, item)
		}
		paths = append(paths, path)
	}
	return paths, created, nil
}

func ensureStackLayerWorktree(ctx context.Context, runtime Runtime, input io.Reader, output io.Writer, repoName string, repository *Repository, existingWorktrees []managedWorktree, branches []string, index int, explicitBase string, reporters CreateReporters) (string, createdWorktree, bool, error) {
	branch := branches[index]
	if existing, err := managedWorktreeByName(existingWorktrees, branch); err == nil {
		if index > 0 {
			if err := repository.setLocalBranchUpstream(branch, branches[index-1]); err != nil {
				return "", createdWorktree{}, false, err
			}
		}
		return existing.Path, createdWorktree{}, false, nil
	}

	var item createdWorktree
	var err error
	if index == 0 {
		upstream := stackBaseUpstream(repository, explicitBase)
		item, err = createWorktreeCheckout(runtime, input, repoName, branch, "", false, upstream)
	} else {
		item, err = createLocalBranchWorktree(runtime, repository, repoName, branch, branches[index-1])
	}
	if err != nil {
		return "", createdWorktree{}, false, err
	}
	if _, err := finalizeCreatedWorktree(ctx, runtime, input, output, item, reporters); err != nil {
		return "", item, true, err
	}
	return item.path, item, true, nil
}

func stackBaseUpstream(repository *Repository, explicitBase string) string {
	trimmed := strings.TrimSpace(explicitBase)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "/") {
		return trimmed
	}
	remoteCandidate := remoteName + "/" + trimmed
	if _, err := repository.git("rev-parse", "--verify", "--quiet", remoteRefPrefix+remoteCandidate); err == nil {
		return remoteCandidate
	}
	return trimmed
}

func resolveCurrentManagedWorktree(runtime Runtime) (registeredRepo, *Repository, managedWorktree, error) {
	selection := repoSelection{runtime: runtime}
	repo, repository, err := selection.tryResolveCurrent()
	if err != nil {
		return registeredRepo{}, nil, managedWorktree{}, err
	}
	worktrees, err := runtime.managedWorktreesFromRepository(repository, repo.Name)
	if err != nil {
		return registeredRepo{}, nil, managedWorktree{}, err
	}
	worktree, err := runtime.selectManagedWorktree(worktrees, "")
	if err != nil {
		return registeredRepo{}, nil, managedWorktree{}, err
	}
	return repo, repository, worktree, nil
}

// stackTrunkBranch resolves the trunk branch name (without remote prefix) for
// `gh stack init --base`.
func stackTrunkBranch(repository *Repository, branchName string, explicitBase string) (string, error) {
	if trimmed := strings.TrimSpace(explicitBase); trimmed != "" {
		return stripRemotePrefix(trimmed, remoteName+"/"), nil
	}
	if branch, ok := remoteUpstreamBranchName(repository, branchName); ok {
		return branch, nil
	}
	headBranch, err := repository.remoteHeadBranch()
	if err != nil {
		return "", err
	}
	return stripFirstSlashSegment(headBranch), nil
}

func remoteUpstreamBranchName(repository *Repository, branchName string) (string, bool) {
	if branchName == "" {
		return "", false
	}
	upstreamRef, err := repository.upstreamReference(branchName)
	if err != nil {
		return "", false
	}
	rest, ok := strings.CutPrefix(string(upstreamRef), remoteRefPrefix)
	if !ok {
		return "", false
	}
	branch := stripFirstSlashSegment(rest)
	return branch, !isEmpty(branch)
}

func stripRemotePrefix(value string, prefix string) string {
	if rest, ok := strings.CutPrefix(value, prefix); ok && !isEmpty(rest) {
		return rest
	}
	return value
}

func stripFirstSlashSegment(value string) string {
	if _, rest, found := strings.Cut(value, "/"); found && !isEmpty(rest) {
		return rest
	}
	return value
}

// runGhStack executes `gh stack <args...>` in dir and returns its stdout.
func runGhStack(ctx context.Context, runtime Runtime, dir string, args ...string) ([]byte, error) {
	ghArgs := make([]string, 0, 1+len(args))
	ghArgs = append(ghArgs, "stack")
	ghArgs = append(ghArgs, args...)
	command := runtime.command(ctx, "gh", ghArgs...)
	command.Dir = dir
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return nil, formatGhStackError(args, err, stdout.String(), stderr.String())
	}
	return stdout.Bytes(), nil
}

func formatGhStackError(args []string, err error, stdout, stderr string) error {
	operation := "gh stack"
	if len(args) > 0 {
		operation = "gh stack " + args[0]
	}
	message := strings.TrimSpace(stderr)
	if message == "" {
		message = strings.TrimSpace(stdout)
	}
	if message == "" {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return fmt.Errorf("%s: %w: %s", operation, err, message)
}

// rollbackCreatedWorktrees removes newly created worktrees and deletes their
// branches in reverse order when a subsequent stack step fails.
func rollbackCreatedWorktrees(repository *Repository, created []createdWorktree) {
	for _, item := range slices.Backward(created) {
		_, _ = repository.git("worktree", "remove", "--force", item.path)
		_, _ = repository.git("branch", "-D", item.branch)
	}
}
