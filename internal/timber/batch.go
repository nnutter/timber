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
