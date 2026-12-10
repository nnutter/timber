// Package stackprune exposes `timber stack prune`.
package stackprune

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Options holds the flags passed to `timber stack prune`.
type Options struct {
	Force  bool
	DryRun bool
}

// Dependencies connects the prune CLI to stack worktree pruning.
type Dependencies struct {
	Prune    func(ctx context.Context, input io.Reader, output io.Writer, raw string, options Options) error
	Complete func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that removes merged worktrees from the active stack.
func New(deps Dependencies) *cobra.Command {
	var options Options
	command := &cobra.Command{
		Use:               "prune [-f|--force] [-n|--dry-run] [name[@repo]]",
		Aliases:           []string{"clean"},
		Short:             "Remove merged worktrees from the active stack",
		Args:              cobra.MaximumNArgs(1),
		RunE:              run(deps, &options),
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().BoolVarP(&options.Force, "force", "f", false, "Force removal of dirty worktrees or worktrees with open TODOs")
	command.Flags().BoolVarP(&options.DryRun, "dry-run", "n", false, "List stack worktrees that would be pruned")
	return command
}

func run(deps Dependencies, options *Options) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		var raw string
		if len(args) == 1 {
			raw = args[0]
		}
		return deps.Prune(
			command.Context(),
			command.InOrStdin(),
			command.ErrOrStderr(),
			raw,
			*options,
		)
	}
}
