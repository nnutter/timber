package timber

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// CreateReporters reports worktree creation and setup warnings.
// SetupWarning is optional; its errors are ignored.
type CreateReporters struct {
	Created      func(io.Writer, string) error
	SetupPrompt  SetupPrompter
	SetupWarning func(io.Writer, SetupKind, error) error
}

type existingWorktreeError struct {
	name string
	path string
}

func (x existingWorktreeError) Error() string {
	return fmt.Sprintf("worktree %q already exists", x.name)
}

// ExistingWorktreePath returns the checkout path for a duplicate create.
func ExistingWorktreePath(err error) (string, bool) {
	existing, ok := errors.AsType[existingWorktreeError](err)
	return existing.path, ok
}

func rejectNonEmptyWorktreeDirectory(worktreePath string) error {
	info, err := os.Stat(worktreePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect worktree directory %q: %w", worktreePath, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("cannot create worktree directory %q: a file already exists at that path", worktreePath)
	}
	entries, err := os.ReadDir(worktreePath)
	if err != nil {
		return fmt.Errorf("read worktree directory %q: %w", worktreePath, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("worktree directory %q already exists", worktreePath)
	}
	return nil
}
