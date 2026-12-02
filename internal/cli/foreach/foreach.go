// Package foreach wires the batch runner into the Timber CLI.
package foreach

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/cli/worktreeoutput"
	batch "github.com/nnutter/timber/internal/foreach"
	"github.com/nnutter/timber/internal/timber"
)

var agents = []string{"antigravity", "claude", "codex", "grok", "muse", "pi"}

// Dependencies connects the CLI to batch discovery and worktree creation.
type Dependencies struct {
	Runtime      timber.Runtime
	CreateMember func(context.Context, io.Reader, io.Writer, string, string, string) (string, error)
	Complete     func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
	CompleteRepo func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that runs jobs across a batch.
func New(deps Dependencies) *cobra.Command {
	var orchestrator string
	var repos []string
	command := new(cobra.Command{
		Use:               "foreach <name> -- <command> [args...]",
		Short:             "Run a command or agent prompt in every worktree of a batch",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: deps.Complete,
	})
	command.Flags().StringVar(&orchestrator, "orchestrator", "rex", "Orchestrator (rex)")
	command.Flags().StringArrayVar(&repos, "repo", nil, "Create or reuse the named worktree in this repository (repeatable)")
	if err := command.RegisterFlagCompletionFunc("repo", deps.CompleteRepo); err != nil {
		panic(err)
	}
	for _, agent := range agents {
		command.Flags().String(agent, "", "Start "+agent+" with the given prompt")
	}
	command.MarkFlagsMutuallyExclusive(agents...)
	command.RunE = func(command *cobra.Command, args []string) error {
		if orchestrator != "rex" {
			return fmt.Errorf("unknown orchestrator %q (available: rex)", orchestrator)
		}
		arguments, err := jobArguments(command, args)
		if err != nil {
			return err
		}
		return run(command, deps, args[0], repos, arguments)
	}
	return command
}

func run(command *cobra.Command, deps Dependencies, raw string, repos, arguments []string) error {
	if len(repos) == 0 {
		members, err := deps.Runtime.BatchWorktrees(raw)
		if err != nil {
			return err
		}
		return batch.Run(command.Context(), deps.Runtime.NewCommand, raw, members, arguments, command.InOrStdin(), command.OutOrStdout())
	}
	name, targets, err := timber.WorktreeTargets(raw, repos)
	if err != nil {
		return err
	}
	if len(targets) < 2 {
		return errors.New("a batch requires at least two repositories")
	}
	var members []timber.WorktreeRef
	setupErr := worktreeoutput.BatchOperation(command.ErrOrStderr(), name, targets, "created", "already exists",
		func(repo string) (string, bool, error) {
			path, err := deps.CreateMember(command.Context(), command.InOrStdin(), command.ErrOrStderr(), repo, name, "")
			if existing, ok := timber.ExistingWorktreePath(err); ok {
				members = append(members, timber.WorktreeRef{Repo: repo, Path: existing})
				return existing, true, nil
			}
			if err != nil {
				return path, false, err
			}
			members = append(members, timber.WorktreeRef{Repo: repo, Path: path})
			return path, false, nil
		})
	if len(members) == 0 {
		return setupErr
	}
	return errors.Join(setupErr, batch.Run(command.Context(), deps.Runtime.NewCommand, name, members, arguments, command.InOrStdin(), command.OutOrStdout()))
}

func jobArguments(command *cobra.Command, args []string) ([]string, error) {
	for _, agent := range agents {
		if !command.Flags().Changed(agent) {
			continue
		}
		return agentArguments(command, args, agent)
	}
	if len(args) > 1 {
		if command.ArgsLenAtDash() == 1 && hasCommandName(args[1]) {
			return args[1:], nil
		}
	}
	return nil, errors.New("use foreach <name> -- <command> or specify an agent prompt")
}

func hasCommandName(name string) bool {
	return name != ""
}

func hasSeparator(command *cobra.Command) bool {
	return command.ArgsLenAtDash() >= 0
}

func agentArguments(command *cobra.Command, args []string, agent string) ([]string, error) {
	if len(args) != 1 || hasSeparator(command) {
		return nil, errors.New("an agent prompt cannot be combined with a command")
	}
	prompt, err := command.Flags().GetString(agent)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("an agent prompt must not be empty")
	}
	if agent == "antigravity" {
		return []string{agent, "--prompt-interactive=" + prompt}, nil
	}
	return []string{agent, "--", prompt}, nil
}

// NewWorker supplies the executable Rex launches inside each terminal.
func NewWorker() *cobra.Command {
	return new(cobra.Command{
		Use:    batch.WorkerCommand + " <directory> <socket> -- <command> [args...]",
		Short:  "Run a batch job inside its Rex terminal",
		Hidden: true,
		Args:   cobra.MinimumNArgs(3),
		RunE: func(command *cobra.Command, args []string) error {
			if command.ArgsLenAtDash() != 2 {
				return errors.New("expected a command after --")
			}
			return batch.RunWorker(args[0], args[1], args[2:], command.InOrStdin(), command.OutOrStdout(), command.ErrOrStderr())
		},
	})
}
