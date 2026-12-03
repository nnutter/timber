package create

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/cli/worktreeoutput"
	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/timber"
)

// Dependencies connects the create CLI to worktree creation and process state.
type Dependencies struct {
	Create       func(ctx context.Context, input io.Reader, output io.Writer, repoName, raw, explicitPath string, hasExplicitPath bool, upstream string) (path string, err error)
	CreateMember func(ctx context.Context, input io.Reader, output io.Writer, repoName, name, upstream string) (string, error)
	ReportPath   func(output io.Writer, path string) error
	Complete     func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
	CompleteRepo func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that creates a managed worktree.
func New(deps Dependencies) *cobra.Command {
	return newCommand(deps, false)
}

// NewBatch constructs the batch command and its create subcommand.
func NewBatch(deps Dependencies) *cobra.Command {
	command := new(cobra.Command{Use: "batch", Short: "Manage named worktrees across repositories"})
	command.AddCommand(newCommand(deps, true))
	return command
}

func newCommand(deps Dependencies, batch bool) *cobra.Command {
	var upstream string
	var repos []string
	command := &cobra.Command{
		Use:               "create [name[@repo]] [path]",
		Short:             "Create a managed Git worktree",
		Args:              cobra.MaximumNArgs(2),
		RunE:              run(deps, &upstream, &repos, batch),
		ValidArgsFunction: deps.Complete,
	}
	if batch {
		command.Use = "create <name[@repo]> --repo <repo> [--repo <repo>...]"
		command.Short = "Create a named Git worktree in each selected repository"
		command.Args = cobra.ExactArgs(1)
	}
	command.Flags().StringVarP(&upstream, "upstream", "u", "", "Upstream branch")
	command.Flags().StringArrayVar(&repos, "repo", nil, "Target repository (repeatable)")
	if err := command.RegisterFlagCompletionFunc("repo", deps.CompleteRepo); err != nil {
		panic(err)
	}
	return command
}

func run(deps Dependencies, upstream *string, repos *[]string, batch bool) func(*cobra.Command, []string) error {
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
		if batch || hasRepoTargets(*repos) {
			if hasExplicitPath {
				return fmt.Errorf("a custom path cannot be used with --repo")
			}
			return runBatch(command, deps, raw, *upstream, *repos, batch)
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
		if existing, ok := timber.ExistingWorktreePath(err); ok {
			if _, err := fmt.Fprintln(command.ErrOrStderr(), display.WarningStyle.Render("warning: worktree already exists: "+existing)); err != nil {
				return err
			}
			worktreePath = existing
		} else if err != nil {
			return err
		}
		return deps.ReportPath(command.OutOrStdout(), worktreePath)
	}
}

func hasRepoTargets(repos []string) bool {
	return len(repos) > 0
}

func runBatch(command *cobra.Command, deps Dependencies, raw, upstream string, repos []string, batch bool) error {
	name, targets, err := timber.WorktreeTargets(raw, repos)
	if err != nil {
		return err
	}
	if batch {
		if len(targets) < 2 {
			return fmt.Errorf("a batch requires at least two repositories")
		}
	}
	return worktreeoutput.BatchOperation(command.ErrOrStderr(), name, targets, "created", "already exists",
		func(repo string) (string, bool, error) {
			path, err := deps.CreateMember(command.Context(), command.InOrStdin(), command.ErrOrStderr(), repo, name, upstream)
			if existing, ok := timber.ExistingWorktreePath(err); ok {
				return existing, true, nil
			}
			return path, false, err
		})
}
