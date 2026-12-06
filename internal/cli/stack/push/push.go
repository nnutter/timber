// Package stackpush exposes `timber stack push`.
package stackpush

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Options holds the flags passed to `timber stack push`.
type Options struct {
	Remote   string
	NoAtomic bool
}

// Dependencies connects the push CLI to stack pushing.
type Dependencies struct {
	Push func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, options Options) error
}

// New constructs the command that pushes the active stack's branches.
func New(deps Dependencies) *cobra.Command {
	var options Options
	command := &cobra.Command{
		Use:   "push",
		Short: "Push the active stack's branches with gh stack push",
		Args:  cobra.NoArgs,
		RunE:  run(deps, &options),
	}
	command.Flags().StringVar(&options.Remote, "remote", "", "Remote to push stack branches to")
	command.Flags().BoolVar(&options.NoAtomic, "no-atomic", false, "Allow partial branch updates instead of an atomic push")
	return command
}

func run(deps Dependencies, options *Options) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, _ []string) error {
		return deps.Push(
			command.Context(),
			command.InOrStdin(),
			command.OutOrStdout(),
			command.ErrOrStderr(),
			*options,
		)
	}
}
