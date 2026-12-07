// Package foreach wires the batch runner into the Timber CLI.
package foreach

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/cli/worktreeoutput"
	batch "github.com/nnutter/timber/internal/foreach"
	"github.com/nnutter/timber/internal/timber"
)

var agents = batch.AgentNames()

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
	jobs := batch.DefaultConcurrency
	command := new(cobra.Command{
		Use:               "foreach <name> [-- <command> [args...]]",
		Short:             "Open a batch dashboard or dispatch a command or agent prompt",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: deps.Complete,
	})
	command.Flags().StringVar(&orchestrator, "orchestrator", "auto", "Orchestrator (auto, rex, or herdr). Auto prefers rex on PATH")
	command.Flags().StringArrayVar(&repos, "repo", nil, "Create or reuse the named worktree in this repository (repeatable)")
	command.Flags().IntVarP(&jobs, "jobs", "j", batch.DefaultConcurrency, "Maximum active commands or agents (0 for unlimited)")
	if err := command.RegisterFlagCompletionFunc("repo", deps.CompleteRepo); err != nil {
		panic(err)
	}
	for _, agent := range agents {
		command.Flags().String(agent, "", "Send a prompt to "+agent+" or start a new conversation")
	}
	command.MarkFlagsMutuallyExclusive(agents...)
	command.RunE = func(command *cobra.Command, args []string) error {
		if jobs < 0 {
			return errors.New("--jobs must not be negative")
		}
		task, err := taskFromArgs(command, args)
		if err != nil {
			return err
		}
		selected, err := selectOrchestrator(orchestrator)
		if err != nil {
			return err
		}
		return run(command, deps, args[0], selected, repos, task, jobs)
	}
	return command
}

func selectOrchestrator(requested string) (string, error) {
	switch requested {
	case "rex", "herdr":
		return requested, nil
	case "auto":
		for _, name := range []string{"rex", "herdr"} {
			if _, err := exec.LookPath(name); err == nil {
				return name, nil
			}
		}
		if _, err := exec.LookPath("herdr-app"); err == nil {
			return "herdr", nil
		}
		return "", errors.New("foreach requires rex or herdr on PATH (Herdr Desktop uses herdr-app)")
	default:
		return "", fmt.Errorf("unknown orchestrator %q (available: auto, rex, herdr)", requested)
	}
}

func run(command *cobra.Command, deps Dependencies, raw, orchestrator string, repos []string, task batch.Task, jobs int) error {
	launch := func(name string, members []timber.WorktreeRef) error {
		return batch.Run(command.Context(), deps.Runtime.NewCommand, deps.Runtime.WorktreeRoot, name, orchestrator, members, task, jobs, command.InOrStdin(), command.OutOrStdout())
	}
	if len(repos) == 0 {
		members, err := deps.Runtime.BatchWorktrees(raw)
		if err != nil {
			return err
		}
		return launch(raw, members)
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
	return errors.Join(setupErr, launch(name, members))
}

func taskFromArgs(command *cobra.Command, args []string) (batch.Task, error) {
	for _, agent := range agents {
		if !command.Flags().Changed(agent) {
			continue
		}
		return agentTask(command, args, agent)
	}
	if len(args) == 1 && !hasSeparator(command) {
		return batch.Task{}, nil
	}
	if len(args) > 1 {
		if command.ArgsLenAtDash() == 1 && hasCommandName(args[1]) {
			return batch.Task{Arguments: args[1:]}, nil
		}
	}
	return batch.Task{}, errors.New("use foreach <name> -- <command> or specify an agent prompt")
}

func hasCommandName(name string) bool {
	return name != ""
}

func hasSeparator(command *cobra.Command) bool {
	return command.ArgsLenAtDash() >= 0
}

func agentTask(command *cobra.Command, args []string, agent string) (batch.Task, error) {
	if len(args) != 1 || hasSeparator(command) {
		return batch.Task{}, errors.New("an agent prompt cannot be combined with a command")
	}
	prompt, err := command.Flags().GetString(agent)
	if err != nil {
		return batch.Task{}, err
	}
	if strings.TrimSpace(prompt) == "" {
		return batch.Task{}, errors.New("an agent prompt must not be empty")
	}
	return batch.Task{Agent: agent, Prompt: prompt}, nil
}

// NewWorker supplies the executable the orchestrator launches inside each terminal.
func NewWorker() *cobra.Command {
	var resultPath, herdrTab string
	var statusID string
	var commandTab bool
	var agentTab bool
	command := new(cobra.Command{
		Use:    batch.WorkerCommand + " <directory> <socket> -- <command> [args...]",
		Short:  "Run a batch job inside its terminal",
		Hidden: true,
		Args:   cobra.MinimumNArgs(2),
		RunE: func(command *cobra.Command, args []string) error {
			if command.ArgsLenAtDash() != 2 {
				return errors.New("expected a command after --")
			}
			if len(args) == 2 {
				if !commandTab {
					return errors.New("expected a command after --")
				}
			}
			if cmp.Or(commandTab, agentTab) {
				return batch.RunTab(command.Context(), args[0], args[1], resultPath, statusID, herdrTab, agentTab, args[2:], command.InOrStdin(), command.OutOrStdout(), command.ErrOrStderr())
			}
			return batch.RunWorker(args[0], args[1], statusID, resultPath, args[2:], command.InOrStdin(), command.OutOrStdout(), command.ErrOrStderr())
		},
	})
	command.Flags().StringVar(&herdrTab, "herdr-tab", "", "Herdr terminal key")
	command.Flags().StringVar(&resultPath, "result-path", "", "Record the command result before opening an interactive shell")
	command.Flags().StringVar(&statusID, "status-id", "timber", "Rex program status ID")
	command.Flags().BoolVar(&commandTab, "command-tab", false, "Keep the terminal available for more commands")
	command.Flags().BoolVar(&agentTab, "agent-tab", false, "Keep the terminal available for more agent conversations")
	return command
}
