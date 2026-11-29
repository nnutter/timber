package create

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// Dependencies connects the create CLI to worktree creation and process state.
type Dependencies struct {
	Create     func(ctx context.Context, input io.Reader, output io.Writer, repoName, raw, explicitPath string, hasExplicitPath bool, upstream string) (path string, err error)
	ReportPath func(output io.Writer, path string) error
	Complete   func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that creates a managed worktree.
func New(deps Dependencies) *cobra.Command {
	var upstream string
	command := &cobra.Command{
		Use:               "create [name[@repo]] [path]",
		Short:             "Create a managed Git worktree",
		Args:              cobra.MaximumNArgs(2),
		RunE:              run(deps, &upstream),
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().StringVarP(&upstream, "upstream", "u", "", "Upstream branch")
	return command
}

func run(deps Dependencies, upstream *string) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		var raw, explicitPath string
		var hasExplicitPath bool
		if len(args) > 0 {
			raw = args[0]
		}
		if len(args) == 2 {
			explicitPath = args[1]
			hasExplicitPath = true
		}
		worktreePath, err := deps.Create(
			command.Context(),
			command.InOrStdin(),
			command.ErrOrStderr(),
			"",
			raw,
			explicitPath,
			hasExplicitPath,
			*upstream,
		)
		if err != nil {
			return err
		}
		return deps.ReportPath(command.OutOrStdout(), worktreePath)
	}
}
