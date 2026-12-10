package timber

import (
	"context"
	"io"
)

// StackPruneOptions configures `timber stack prune`.
type StackPruneOptions struct {
	Force  bool
	DryRun bool
}

type stackReparent struct {
	branch         string
	parent         string
	isRemoteParent bool
}

type stackPrunePlan struct {
	stackContext
	toRemove  []managedWorktree
	remaining []string
	reparents []stackReparent
}

func stackPrune(ctx context.Context, runtime Runtime, input io.Reader, output io.Writer, raw string, options StackPruneOptions, reporters PruneReporters) error {
	if err := validatePruneReporters(false, options.DryRun, nil, reporters); err != nil {
		return err
	}
	loaded, err := loadStackContext(ctx, runtime, input, raw, "timber prune")
	if err != nil {
		return err
	}
	plan, err := buildStackPrunePlan(loaded)
	if err != nil {
		return err
	}
	if len(plan.toRemove) == 0 {
		return nil
	}
	if !options.Force {
		if err := preflightStackPrune(plan); err != nil {
			return err
		}
	}
	if options.DryRun {
		return reportPruneDryRun(runtime, output, plan.toRemove, reporters)
	}
	return executeStackPrune(ctx, output, plan, options.Force, reporters)
}

func buildStackPrunePlan(loaded stackContext) (stackPrunePlan, error) {
	trunkRef, err := resolveStackPruneTrunkRef(loaded)
	if err != nil {
		return stackPrunePlan{}, err
	}

	plan := stackPrunePlan{stackContext: loaded}
	var prevRemaining string
	var sawMergedSincePrev bool
	for _, branch := range loaded.branches {
		if stackBranchIsMerged(loaded.repository, branch, trunkRef) {
			sawMergedSincePrev = true
			if wt, ok := loaded.worktrees[branch.Name]; ok {
				plan.toRemove = append(plan.toRemove, wt)
			}
			continue
		}
		plan.remaining = append(plan.remaining, branch.Name)
		if sawMergedSincePrev {
			plan.reparents = append(plan.reparents, newStackReparent(branch.Name, prevRemaining, loaded.trunk))
		}
		prevRemaining = branch.Name
		sawMergedSincePrev = false
	}
	return plan, nil
}

func resolveStackPruneTrunkRef(loaded stackContext) (string, error) {
	if allStackBranchesMarkedMerged(loaded.branches) {
		return "", nil
	}
	if err := loaded.repository.fetchOrigin(); err != nil {
		return "", err
	}
	remoteTrunk := remoteName + "/" + loaded.trunk
	remoteExists, err := loaded.repository.branchStillExists(referenceName(remoteRefPrefix + remoteTrunk))
	if err != nil {
		return "", err
	}
	if remoteExists {
		return remoteTrunk, nil
	}
	localExists, err := loaded.repository.branchExists(loaded.trunk)
	if err != nil {
		return "", err
	}
	if localExists {
		return loaded.trunk, nil
	}
	return "", nil
}

func allStackBranchesMarkedMerged(branches []StackViewBranch) bool {
	for _, branch := range branches {
		if !branch.IsMerged {
			return false
		}
	}
	return true
}

func stackBranchIsMerged(repository *Repository, branch StackViewBranch, trunkRef string) bool {
	if branch.IsMerged {
		return true
	}
	if isEmpty(trunkRef) {
		return false
	}
	return isAncestor(repository, branch.Name, trunkRef)
}

func newStackReparent(branchName, prevRemaining, trunk string) stackReparent {
	if prevRemaining == "" {
		return stackReparent{
			branch:         branchName,
			parent:         remoteName + "/" + trunk,
			isRemoteParent: true,
		}
	}
	return stackReparent{
		branch: branchName,
		parent: prevRemaining,
	}
}

func preflightStackPrune(plan stackPrunePlan) error {
	for _, wt := range plan.toRemove {
		if err := checkMergedWorktreeForRemoval(plan.runtime, wt); err != nil {
			return err
		}
	}
	return nil
}

func executeStackPrune(ctx context.Context, output io.Writer, plan stackPrunePlan, force bool, reporters PruneReporters) error {
	if _, err := runGhStack(ctx, plan.runtime, plan.target.Path, "unstack", "--local"); err != nil {
		return err
	}
	for _, wt := range plan.toRemove {
		result, err := plan.runtime.removeVerifiedWorktree(plan.repository, wt, force, nil)
		if err != nil {
			return err
		}
		if err := reporters.Removal(output, result.worktree.Name, result.worktree.shortCommitHash(), result.worktree.Path, result.removingCurrentDirectory); err != nil {
			return err
		}
	}
	if err := applyStackReparents(plan.repository, plan.reparents); err != nil {
		return err
	}
	return reregisterStackBranches(ctx, plan.runtime, plan.barePath, plan.trunk, plan.remaining, plan.worktrees)
}

func applyStackReparents(repository *Repository, reparents []stackReparent) error {
	for _, item := range reparents {
		exists, err := repository.branchExists(item.branch)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if item.isRemoteParent {
			if err := repository.setBranchUpstream(item.branch, item.parent); err != nil {
				return err
			}
			continue
		}
		if err := repository.setLocalBranchUpstream(item.branch, item.parent); err != nil {
			return err
		}
	}
	return nil
}
