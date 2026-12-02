// Package foreach wires the batch runner into the Timber CLI.
package foreach

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"

	batch "github.com/nnutter/timber/internal/foreach"
	"github.com/nnutter/timber/internal/timber"
)

var agents = []string{"antigravity", "claude", "codex", "grok", "muse", "pi"}

// Dependencies connects the CLI to batch discovery.
type Dependencies struct {
	Runtime  timber.Runtime
	Complete func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that runs jobs across a batch.
func New(deps Dependencies) *cobra.Command {
	command := new(cobra.Command{
		Use:               "foreach <name> -- <command> [args...]",
		Short:             "Run a command or agent prompt in every worktree of a batch",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: deps.Complete,
	})
	for _, agent := range agents {
		command.Flags().String(agent, "", "Start "+agent+" with the given prompt")
	}
	command.MarkFlagsMutuallyExclusive(agents...)
	command.RunE = func(command *cobra.Command, args []string) error {
		arguments, err := jobArguments(command, args)
		if err != nil {
			return err
		}
		name := args[0]
		members, err := deps.Runtime.BatchWorktrees(name)
		if err != nil {
			return err
		}
		return batch.Run(command.Context(), deps.Runtime.NewCommand, name, members, arguments, command.InOrStdin(), command.OutOrStdout())
	}
	return command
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
