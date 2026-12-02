package timber

import (
	"fmt"
	"slices"
	"strings"
)

// WorktreeTargets combines the repository qualifier and repeatable repo flags
// in selection order. Repository lookup happens when each target is operated on.
func WorktreeTargets(raw string, repos []string) (string, []string, error) {
	name, qualifier, qualified := strings.CutLast(raw, "@")
	if !qualified {
		name = raw
	} else if qualifier == "" {
		return "", nil, fmt.Errorf("missing repository name after @")
	}
	if name == "" {
		return "", nil, fmt.Errorf("a worktree name is required")
	}
	if err := ValidateWorktreeName(name); err != nil {
		return "", nil, err
	}
	targets := make([]string, 0, len(repos)+1)
	if qualified {
		if err := validateRepoName(qualifier); err != nil {
			return "", nil, err
		}
		targets = append(targets, qualifier)
	}
	for _, repo := range repos {
		if err := validateRepoName(repo); err != nil {
			return "", nil, err
		}
		if !slices.Contains(targets, repo) {
			targets = append(targets, repo)
		}
	}
	return name, targets, nil
}

func batchNames(worktrees []managedWorktree) map[string]bool {
	firstRepo := make(map[string]string)
	batches := make(map[string]bool)
	for _, worktree := range worktrees {
		if first, ok := firstRepo[worktree.Name]; ok {
			if first != worktree.Repo {
				batches[worktree.Name] = true
			}
			continue
		}
		firstRepo[worktree.Name] = worktree.Repo
	}
	return batches
}

func filterBatches(worktrees []managedWorktree, repo string) []managedWorktree {
	batches := batchNames(worktrees)
	namesInRepo := make(map[string]bool)
	if repo != "" {
		for _, worktree := range worktrees {
			if worktree.Repo == repo {
				namesInRepo[worktree.Name] = true
			}
		}
	}
	return slices.DeleteFunc(worktrees, func(worktree managedWorktree) bool {
		if repo != "" {
			return !batches[worktree.Name] || isSame(namesInRepo[worktree.Name], false)
		}
		return !batches[worktree.Name]
	})
}
