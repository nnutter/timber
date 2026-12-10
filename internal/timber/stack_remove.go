package timber

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
)

type stackRemovePlan struct {
	runtime    Runtime
	repository *Repository
	barePath   string
	target     managedWorktree
	trunk      string
	branches   []StackViewBranch
	targetIdx  int
	worktrees  map[string]managedWorktree
}

func (plan stackRemovePlan) hasUpperLayer() bool {
	return plan.targetIdx+1 < len(plan.branches)
}

func (plan stackRemovePlan) newParentForChild() (string, bool) {
	if plan.targetIdx == 0 {
		return remoteName + "/" + plan.trunk, true
	}
	return plan.branches[plan.targetIdx-1].Name, false
}

func (plan stackRemovePlan) rebasedUpperBranchRefs() []referenceName {
	if !plan.shouldRebaseUpperLayers() {
		return nil
	}
	var refs []referenceName
	for i := plan.targetIdx + 1; i < len(plan.branches); i++ {
		branch := plan.branches[i]
		if branch.IsMerged {
			continue
		}
		refs = append(refs, branchReference(branch.Name))
	}
	return refs
}

func (plan stackRemovePlan) shouldRebaseUpperLayers() bool {
	if !plan.hasUpperLayer() {
		return false
	}
	return !plan.targetIsMerged()
}

func (plan stackRemovePlan) targetIsMerged() bool {
	return plan.branches[plan.targetIdx].IsMerged
}

func stackRemove(ctx context.Context, runtime Runtime, input io.Reader, raw string, force bool) (RemoveResult, error) {
	plan, err := loadStackRemovePlan(ctx, runtime, input, raw)
	if err != nil {
		return RemoveResult{}, err
	}
	observedOn, err := preflightStackRemove(plan, force)
	if err != nil {
		return RemoveResult{}, err
	}
	if err := repairStackUpperLayers(plan); err != nil {
		return RemoveResult{}, err
	}
	if _, err := runGhStack(ctx, runtime, plan.target.Path, "unstack", "--local"); err != nil {
		return RemoveResult{}, err
	}

	result, err := runtime.removeVerifiedWorktree(plan.repository, plan.target, force, observedOn)
	if err != nil {
		return RemoveResult{}, err
	}
	if err := reregisterRemainingStack(ctx, plan); err != nil {
		return RemoveResult{}, err
	}
	return result.removeResult(), nil
}

func loadStackRemovePlan(ctx context.Context, runtime Runtime, input io.Reader, raw string) (stackRemovePlan, error) {
	selection := repoSelection{runtime: runtime}
	repo, repository, target, err := selection.resolveQualifiedWorktree(input, raw)
	if err != nil {
		return stackRemovePlan{}, err
	}
	view, inStack, err := probeStackView(ctx, runtime, target.Path)
	if err != nil {
		return stackRemovePlan{}, err
	}
	if !inStack {
		return stackRemovePlan{}, fmt.Errorf("worktree %q is not part of a gh stack; use timber remove instead", target.Name)
	}
	targetBranch := target.branchName()
	targetIdx := slices.IndexFunc(view.Branches, func(branch StackViewBranch) bool {
		return branch.Name == targetBranch
	})
	if targetIdx < 0 {
		return stackRemovePlan{}, fmt.Errorf("branch %q is not listed in the active gh stack", targetBranch)
	}
	trunk := view.Trunk
	if trunk == "" {
		trunk, err = stackTrunkBranch(repository, view.Branches[0].Name, "")
		if err != nil {
			return stackRemovePlan{}, err
		}
	}
	worktrees, err := stackWorktreesByBranch(runtime, repository, repo.Name)
	if err != nil {
		return stackRemovePlan{}, err
	}
	return stackRemovePlan{
		runtime:    runtime,
		repository: repository,
		barePath:   repo.BarePath,
		target:     target,
		trunk:      trunk,
		branches:   view.Branches,
		targetIdx:  targetIdx,
		worktrees:  worktrees,
	}, nil
}

func preflightStackRemove(plan stackRemovePlan, force bool) ([]string, error) {
	var observedOn []string
	if !force {
		var err error
		observedOn, err = preflightStackTarget(plan)
		if err != nil {
			return nil, err
		}
	}
	if !plan.shouldRebaseUpperLayers() {
		return observedOn, nil
	}
	return observedOn, preflightCleanUpperWorktrees(plan)
}

func preflightStackTarget(plan stackRemovePlan) ([]string, error) {
	if err := plan.runtime.checkWorktreeTodoForRemoval(plan.target); err != nil {
		return nil, err
	}
	if plan.targetIsMerged() {
		clean, err := worktreeIsClean(plan.runtime, plan.target.Path)
		if err != nil {
			return nil, err
		}
		if !clean {
			return nil, fmt.Errorf("worktree %q is not clean", plan.target.Name)
		}
		return nil, nil
	}
	_, observedOn, err := refuseUnsafeRemoval(plan.runtime, plan.repository, plan.target, plan.target.Name, false, plan.rebasedUpperBranchRefs()...)
	return observedOn, err
}

func preflightCleanUpperWorktrees(plan stackRemovePlan) error {
	for i := plan.targetIdx + 1; i < len(plan.branches); i++ {
		branch := plan.branches[i]
		if branch.IsMerged {
			continue
		}
		wt, ok := plan.worktrees[branch.Name]
		if !ok {
			return fmt.Errorf("stack branch %q has no managed worktree", branch.Name)
		}
		inProgress, err := worktreeHasRebaseInProgress(plan.runtime, wt.Path)
		if err != nil {
			return err
		}
		if inProgress {
			return fmt.Errorf("worktree %q (%s) has a rebase in progress", branch.Name, wt.Path)
		}
		clean, err := worktreeIsClean(plan.runtime, wt.Path)
		if err != nil {
			return err
		}
		if !clean {
			return fmt.Errorf("worktree %q (%s) has uncommitted changes", branch.Name, wt.Path)
		}
	}
	return nil
}

func repairStackUpperLayers(plan stackRemovePlan) error {
	if !plan.hasUpperLayer() {
		return nil
	}
	child := plan.branches[plan.targetIdx+1]
	newParent, isRemoteParent := plan.newParentForChild()

	if plan.shouldRebaseUpperLayers() {
		if err := rebaseUpperLayersAroundRemoved(plan, newParent); err != nil {
			return err
		}
	}
	if isRemoteParent {
		return plan.repository.setBranchUpstream(child.Name, newParent)
	}
	return plan.repository.setLocalBranchUpstream(child.Name, newParent)
}

func rebaseUpperLayersAroundRemoved(plan stackRemovePlan, newParent string) error {
	targetBranch := plan.branches[plan.targetIdx].Name
	targetTipResult, err := plan.repository.git("rev-parse", targetBranch)
	if err != nil {
		return fmt.Errorf("read tip of %q: %w", targetBranch, err)
	}
	targetTip := strings.TrimSpace(targetTipResult.stdout)

	for i := plan.targetIdx + 1; i < len(plan.branches); i++ {
		branch := plan.branches[i]
		if branch.IsMerged {
			continue
		}
		wt := plan.worktrees[branch.Name]
		parentRef := newParent
		oldBase := targetTip
		if i > plan.targetIdx+1 {
			parentRef = plan.branches[i-1].Name
			oldBase = branch.Base
		}
		if err := rebaseOneUpperLayer(plan.runtime, plan.repository, wt.Path, branch.Name, parentRef, oldBase); err != nil {
			return err
		}
	}
	return nil
}

func rebaseOneUpperLayer(runtime Runtime, repository *Repository, worktreePath, branchName, newParent, oldBase string) error {
	args := []string{"rebase"}
	if !isEmpty(oldBase) && isAncestor(repository, oldBase, branchName) {
		args = append(args, "--onto", newParent, oldBase)
	} else {
		args = append(args, newParent)
	}
	if _, err := gitOutput(runtime, worktreePath, args...); err != nil {
		return fmt.Errorf("rebase %q onto %q in %s while removing parent branch: %w", branchName, newParent, worktreePath, err)
	}
	return nil
}

func reregisterRemainingStack(ctx context.Context, plan stackRemovePlan) error {
	remaining := make([]string, 0, len(plan.branches)-1)
	var survivingPath string
	for i, branch := range plan.branches {
		if i == plan.targetIdx {
			continue
		}
		remaining = append(remaining, branch.Name)
		if survivingPath == "" {
			if wt, ok := plan.worktrees[branch.Name]; ok {
				survivingPath = wt.Path
			}
		}
	}
	if len(remaining) == 0 {
		return nil
	}
	if survivingPath == "" {
		survivingPath = plan.barePath
	}
	initArgs := make([]string, 0, 3+len(remaining))
	initArgs = append(initArgs, "init", "--base", plan.trunk)
	initArgs = append(initArgs, remaining...)
	_, err := runGhStack(ctx, plan.runtime, survivingPath, initArgs...)
	return err
}
