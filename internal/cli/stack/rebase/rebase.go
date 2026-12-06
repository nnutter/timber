// Package stackrebase exposes `timber stack rebase`.
package stackrebase

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Options holds the flags passed to `timber stack rebase`.
type Options struct {
	Upstack               bool
	Downstack             bool
	NoTrunk               bool
	Remote                string
	CommitterDateIsAuthor bool
	Continue              bool
	Abort                 bool
}

// Dependencies connects the rebase CLI to stack rebasing.
type Dependencies struct {
	Rebase func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, options Options) error
}

// New constructs the command that cascades rebase across stack worktrees.
func New(deps Dependencies) *cobra.Command {
	var options Options
	var preserveDates bool
	command := &cobra.Command{
		Use:   "rebase",
		Short: "Rebase stack worktrees onto their parent branches",
		Args:  cobra.NoArgs,
		RunE:  run(deps, &options, &preserveDates),
	}
	command.Flags().BoolVar(&options.Upstack, "upstack", false, "Only rebase from the current worktree to the top of the stack")
	command.Flags().BoolVar(&options.Downstack, "downstack", false, "Only rebase from the bottom of the stack up to the current worktree")
	command.Flags().BoolVar(&options.NoTrunk, "no-trunk", false, "Skip fetching and rebasing the bottom layer onto the trunk branch")
	command.Flags().StringVar(&options.Remote, "remote", "", "Remote to fetch the trunk branch from")
	command.Flags().BoolVar(&options.CommitterDateIsAuthor, "committer-date-is-author-date", false, "Use the author date as the committer date during rebase")
	command.Flags().BoolVar(&preserveDates, "preserve-dates", false, "Alias for --committer-date-is-author-date")
	command.Flags().BoolVar(&options.Continue, "continue", false, "Resume an in-progress stack rebase after resolving conflicts")
	command.Flags().BoolVar(&options.Abort, "abort", false, "Abort an in-progress stack rebase")
	return command
}

func run(deps Dependencies, options *Options, preserveDates *bool) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, _ []string) error {
		resolved := *options
		if *preserveDates {
			resolved.CommitterDateIsAuthor = true
		}
		return deps.Rebase(
			command.Context(),
			command.InOrStdin(),
			command.OutOrStdout(),
			command.ErrOrStderr(),
			resolved,
		)
	}
}
