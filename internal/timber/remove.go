package timber

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RemoveResult describes a removed managed worktree for CLI reporting.
type RemoveResult struct {
	Name                     string
	ShortHash                string
	Path                     string
	RemovingCurrentDirectory bool
	ObservedOn               []string
}

type worktreeRemovalResult struct {
	worktree                 managedWorktree
	removingCurrentDirectory bool
	observedOn               []string
}

func (x worktreeRemovalResult) removeResult() RemoveResult {
	return RemoveResult{
		Name:                     x.worktree.Name,
		ShortHash:                x.worktree.shortCommitHash(),
		Path:                     x.worktree.Path,
		RemovingCurrentDirectory: x.removingCurrentDirectory,
		ObservedOn:               x.observedOn,
	}
}

type missingWorktreeError struct {
	name        string
	unqualified bool
}

func (x missingWorktreeError) Error() string {
	if x.unqualified {
		return fmt.Sprintf("worktree %s not found", x.name)
	}
	return fmt.Sprintf("unknown worktree %q", x.name)
}

// WorktreeAlreadyRemoved reports whether a named worktree was absent.
func WorktreeAlreadyRemoved(err error) bool {
	_, ok := errors.AsType[missingWorktreeError](err)
	return ok
}

// removeEmptyParents removes path and empty ancestor directories up to (but not
// including) stopPath or the filesystem root.
func removeEmptyParents(path string, stopPath string) error {
	current := canonicalPath(path)
	stopPath = canonicalPath(stopPath)

	for {
		if current == stopPath || isSame(current, string(filepath.Separator)) {
			return nil
		}
		if !pathIsWithin(stopPath, current) {
			return nil
		}

		err := os.Remove(current)
		if err == nil {
			current = filepath.Dir(current)
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			current = filepath.Dir(current)
			continue
		}
		if isNotEmptyError(err) {
			return nil
		}
		return fmt.Errorf("remove %q: %w", current, err)
	}
}
