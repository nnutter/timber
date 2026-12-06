package remove

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/cli/worktreeoutput"
	"github.com/nnutter/timber/internal/timber"
)

// Dependencies connects the remove CLI to worktree removal and process state.
type Dependencies struct {
	Remove        func(io.Reader, string, bool) (timber.RemoveResult, error)
	Complete      func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
	CompleteRepo  func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
	RenderStatus  func(string) string
	RenderWarning func(string) string
}

// New constructs the command that removes a managed worktree.
func New(deps Dependencies) *cobra.Command {
	var force bool
	var repos []string
	command := &cobra.Command{
		Use:               "remove [-f|--force] [name[@repo]]",
		Aliases:           []string{"rm"},
		Short:             "Remove a managed Git worktree",
		Args:              cobra.MaximumNArgs(1),
		RunE:              run(deps, &force, &repos),
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().BoolVarP(&force, "force", "f", false, "Force removal")
	command.Flags().StringArrayVar(&repos, "repo", nil, "Target repository (repeatable)")
	if err := command.RegisterFlagCompletionFunc("repo", deps.CompleteRepo); err != nil {
		panic(err)
	}
	return command
}

func run(deps Dependencies, force *bool, repos *[]string) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		var raw string
		if len(args) == 1 {
			raw = args[0]
		}
		output := command.ErrOrStderr()
		if len(*repos) > 0 {
			name, targets, err := timber.WorktreeTargets(raw, *repos)
			if err != nil {
				return err
			}
			return worktreeoutput.BatchOperation(output, name, targets, "removed", "already removed",
				func(repo string) (string, bool, error) {
					result, err := deps.Remove(command.InOrStdin(), name+"@"+repo, *force)
					if timber.WorktreeAlreadyRemoved(err) {
						return "", true, nil
					}
					detail := result.Path
					if summary := worktreeoutput.FormatObservedOn(result.ObservedOn); summary != "" {
						detail += "\n" + summary
					}
					if result.RemovingCurrentDirectory {
						detail += "\n" + deps.RenderWarning("current directory was removed")
					}
					return detail, false, err
				})
		}
		result, err := deps.Remove(command.InOrStdin(), raw, *force)
		if timber.WorktreeAlreadyRemoved(err) {
			_, err := fmt.Fprintln(output, deps.RenderWarning(fmt.Sprintf("warning: worktree %q already removed", raw)))
			return err
		}
		if err != nil {
			return err
		}
		return worktreeoutput.ReportRemoval(output, deps.RenderStatus, deps.RenderWarning, result.Name, result.ShortHash, result.Path, result.RemovingCurrentDirectory, result.ObservedOn...)
	}
}
