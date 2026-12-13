package todo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	tododata "github.com/nnutter/timber/internal/timber/todo"
)

// pruneCommandOptions holds the flags of `timber todo prune`.
type pruneCommandOptions struct {
	deps     Dependencies
	dryRun   bool
	worktree bool
	both     bool
}

// newPruneCommand constructs the command that removes completed TODO items
// from the selected lists.
func newPruneCommand(deps Dependencies) *cobra.Command {
	options := &pruneCommandOptions{deps: deps}
	command := &cobra.Command{
		Use:               "prune [name[@repo]|@repo]",
		Short:             "Remove completed TODO items and keep items with open children",
		Args:              cobra.MaximumNArgs(1),
		RunE:              options.Execute,
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().BoolVarP(&options.dryRun, "dry-run", "n", false, "List the completed TODO items that would be removed")
	command.Flags().BoolVar(&options.worktree, "worktree", false, "Prune the worktree TODO list instead of the repository list")
	command.Flags().BoolVar(&options.both, "both", false, "Prune the repository and worktree TODO lists together")
	return command
}

func (x *pruneCommandOptions) Execute(command *cobra.Command, args []string) error {
	dirs, err := resolveTodoDirs(x.deps, command.InOrStdin(), args, x.worktree, x.both)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		path, err := migratedTodoPath(dir)
		if err != nil {
			return fmt.Errorf("migrate repository TODO file: %w", err)
		}
		if err := x.pruneFile(command, path); err != nil {
			return err
		}
	}
	return nil
}

// pruneFile prunes one TODO list. A missing list is not an error because
// `timber todo` creates the file lazily, and pruning must not create it.
func (x *pruneCommandOptions) pruneFile(command *cobra.Command, path string) error {
	contents, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return x.report(command, path, tododata.PruneOutcome{})
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	pruned, outcome := tododata.PruneCompleted(string(contents))
	if x.dryRun {
		return x.report(command, path, outcome)
	}
	if pruned != string(contents) {
		if err := writeTodoFile(path, pruned); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return x.report(command, path, outcome)
}

// report writes the outcome to stderr so callers can rely on stdout being
// empty.
func (x *pruneCommandOptions) report(command *cobra.Command, path string, outcome tododata.PruneOutcome) error {
	var lines []string
	switch {
	case len(outcome.Removed) == 0:
		lines = append(lines, "nothing to prune in "+path)
	case x.dryRun:
		lines = append(lines, fmt.Sprintf("would prune %s from %s:", countItems(len(outcome.Removed)), path))
		for _, entry := range outcome.Removed {
			lines = append(lines, "  - "+entry.Title)
		}
	default:
		lines = append(lines, fmt.Sprintf("pruned %s from %s", countItems(len(outcome.Removed)), path))
	}
	if len(outcome.Kept) > 0 {
		lines = append(lines, fmt.Sprintf("kept %s with open children:", countItems(len(outcome.Kept))))
		for _, entry := range outcome.Kept {
			lines = append(lines, "  - [x] "+entry.Title)
		}
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(command.ErrOrStderr(), x.deps.RenderStatus(line)); err != nil {
			return err
		}
	}
	return nil
}

// countItems names a number of completed items for the status line.
func countItems(count int) string {
	if count == 1 {
		return "1 completed item"
	}
	return fmt.Sprintf("%d completed items", count)
}
