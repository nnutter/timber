// Package stacksubmit exposes `timber stack submit`.
package stacksubmit

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Options holds the flags passed to `timber stack submit`.
type Options struct {
	Auto     bool
	Open     bool
	Draft    bool
	Remote   string
	NoAtomic bool
}

// Dependencies connects the submit CLI to stack submission.
type Dependencies struct {
	Submit func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, options Options) error
}

// New constructs the command that publishes the active stack as GitHub PRs.
func New(deps Dependencies) *cobra.Command {
	var options Options
	command := &cobra.Command{
		Use:   "submit",
		Short: "Push branches and create or update the GitHub PR stack",
		Args:  cobra.NoArgs,
		RunE:  run(deps, &options),
	}
	command.Flags().BoolVar(&options.Auto, "auto", false, "Skip the interactive editor and use generated PR titles")
	command.Flags().BoolVar(&options.Open, "open", false, "Mark pull requests as ready for review")
	command.Flags().BoolVar(&options.Draft, "draft", false, "Create pull requests as drafts")
	command.Flags().StringVar(&options.Remote, "remote", "", "Remote to push stack branches to")
	command.Flags().BoolVar(&options.NoAtomic, "no-atomic", false, "Allow partial branch updates instead of an atomic push")
	return command
}

func run(deps Dependencies, options *Options) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, _ []string) error {
		return deps.Submit(
			command.Context(),
			command.InOrStdin(),
			command.OutOrStdout(),
			command.ErrOrStderr(),
			*options,
		)
	}
}
