// Package stackinit exposes `timber stack init`.
package stackinit

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Options holds the flags passed to `timber stack init`.
type Options struct {
	Base string
}

// Dependencies connects the init CLI to stack initialization.
type Dependencies struct {
	Init       func(ctx context.Context, input io.Reader, output io.Writer, rawArgs []string, options Options) (string, error)
	ReportPath func(output io.Writer, path string) error
	Complete   func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that initializes a worktree stack.
func New(deps Dependencies) *cobra.Command {
	var options Options
	command := &cobra.Command{
		Use:               "init [name[@repo] [name...]]",
		Short:             "Initialize a stack of managed worktrees",
		RunE:              run(deps, &options),
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().StringVarP(&options.Base, "base", "b", "", "Base trunk branch for the stack")
	return command
}

func run(deps Dependencies, options *Options) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		worktreePath, err := deps.Init(
			command.Context(),
			command.InOrStdin(),
			command.ErrOrStderr(),
			args,
			*options,
		)
		if err != nil {
			return err
		}
		if len(args) == 0 {
			return nil
		}
		if worktreePath == "" {
			return nil
		}
		return deps.ReportPath(command.OutOrStdout(), worktreePath)
	}
}
