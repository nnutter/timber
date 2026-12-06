// Package stackremove exposes `timber stack remove`.
package stackremove

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/cli/worktreeoutput"
)

// Dependencies connects the remove CLI to stack worktree removal.
type Dependencies struct {
	Remove        func(ctx context.Context, input io.Reader, raw string, force bool) (name, shortHash, path string, removingCurrentDirectory bool, err error)
	Complete      func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
	RenderStatus  func(string) string
	RenderWarning func(string) string
}

// New constructs the command that removes a worktree from the active stack.
func New(deps Dependencies) *cobra.Command {
	var force bool
	command := &cobra.Command{
		Use:               "remove [-f|--force] [name[@repo]]",
		Aliases:           []string{"rm"},
		Short:             "Remove a worktree from the stack and repair remaining layers",
		Args:              cobra.MaximumNArgs(1),
		RunE:              run(deps, &force),
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().BoolVarP(&force, "force", "f", false, "Force removal")
	return command
}

func run(deps Dependencies, force *bool) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		var raw string
		if len(args) == 1 {
			raw = args[0]
		}
		name, shortHash, path, removingCurrentDirectory, err := deps.Remove(
			command.Context(),
			command.InOrStdin(),
			raw,
			*force,
		)
		if err != nil {
			return err
		}
		return worktreeoutput.ReportRemoval(command.ErrOrStderr(), deps.RenderStatus, deps.RenderWarning, name, shortHash, path, removingCurrentDirectory)
	}
}
