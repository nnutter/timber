// Package stackadd exposes `timber stack add`.
package stackadd

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Dependencies connects the add CLI to adding a stacked worktree.
type Dependencies struct {
	Add        func(ctx context.Context, input io.Reader, output io.Writer, name string) (string, error)
	ReportPath func(output io.Writer, path string) error
}

// New constructs the command that adds a worktree on top of the current stack.
func New(deps Dependencies) *cobra.Command {
	return &cobra.Command{
		Use:   "add [name]",
		Short: "Create a stacked worktree on top of the current worktree",
		Args:  cobra.MaximumNArgs(1),
		RunE:  run(deps),
	}
}

func run(deps Dependencies) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		var name string
		if len(args) == 1 {
			name = args[0]
		}
		worktreePath, err := deps.Add(
			command.Context(),
			command.InOrStdin(),
			command.ErrOrStderr(),
			name,
		)
		if err != nil {
			return err
		}
		return deps.ReportPath(command.OutOrStdout(), worktreePath)
	}
}
