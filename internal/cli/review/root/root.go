// Package root assembles the review command tree.
package root

import (
	"context"
	"errors"
	"io"

	charmlog "charm.land/log/v2"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/cli/hooks/commitmsg"
	"github.com/nnutter/timber/internal/cli/review/approve"
	"github.com/nnutter/timber/internal/cli/review/auto"
	"github.com/nnutter/timber/internal/cli/review/cache"
	"github.com/nnutter/timber/internal/cli/review/commits"
	"github.com/nnutter/timber/internal/cli/review/feedback"
	"github.com/nnutter/timber/internal/cli/review/files"
	"github.com/nnutter/timber/internal/cli/review/log"
	"github.com/nnutter/timber/internal/cli/review/picker"
	"github.com/nnutter/timber/internal/cli/review/reset"
	"github.com/nnutter/timber/internal/cli/review/status"
	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/process"
	coreconfig "github.com/nnutter/timber/internal/timber/config"
	"github.com/nnutter/timber/internal/timber/review"
)

// Command houses setup state for the root command.
type Command struct {
	Service     review.Service
	Input       io.Reader
	Output      io.Writer
	Terminal    io.Writer
	LoadModels  func() (coreconfig.Models, error)
	JSON        bool
	Debug       bool
	outputError error
}

func (c *Command) build() *cobra.Command {
	writer := c.Terminal
	if writer == nil {
		writer = io.Discard
	}
	logger := charmlog.New(writer)
	c.Service.Repository = review.NewRepository(c.Service.Repository.Dir, logger)
	root := &cobra.Command{
		Use:   "review",
		Short: "Review feature-branch commit stacks with tuicr",
		Long:  "Timber review tracks review of exact commit stacks against the configured Git upstream.\nApproval never transfers to rewritten commits or added fixups.\nRun without a subcommand in a terminal to pick a stack to review.",
		Args:  cobra.NoArgs,
		RunE:  c.runPicker,
	}
	root.PersistentPreRun = func(_ *cobra.Command, _ []string) {
		if c.Debug {
			logger.SetLevel(charmlog.DebugLevel)
		}
	}
	root.PersistentFlags().BoolVar(&c.Debug, "debug", false, "Write diagnostic logs to stderr")
	root.PersistentFlags().BoolVar(&c.JSON, "json", c.JSON, "Emit a versioned JSON result without interactive prompts")
	root.AddCommand(reviewCommitMessageHook(c.Service.Repository.Dir))
	approve.Install(root, c.Service, c.Output)
	auto.Install(root, c.Service, c.Output, c.LoadModels)
	cache.Install(root, c.Service.Repository, c.Output)
	commits.Install(root, c.Service, c.Input, c.Output, c.Terminal)
	feedback.Install(root, c.Service, c.Output)
	files.Install(root, c.Service, c.Input, c.Output, c.Terminal)
	log.Install(root, c.Service, c.Input, c.Output, c.Terminal)
	reset.Install(root, c.Service, c.Output)
	status.Install(root, c.Service, c.Output)
	return root
}

// runPicker runs the bare-review picker loop. JSON mode needs a
// subcommand because a picker cannot emit a structured result.
func (c *Command) runPicker(cmd *cobra.Command, _ []string) error {
	if c.JSON {
		return errors.New("timber review --json needs a subcommand; use timber review status --json")
	}
	return picker.New(c.Service, c.Input, c.Output, c.Terminal).Run(cmd.Context())
}

// New builds the root command and installs every sub-command onto it.
func New(svc review.Service, in io.Reader, out, term io.Writer, jsonDef bool, loadModels func() (coreconfig.Models, error)) *cobra.Command {
	c := &Command{
		Service:    svc,
		Input:      in,
		Output:     out,
		Terminal:   term,
		LoadModels: loadModels,
		JSON:       jsonDef,
	}
	return c.build()
}

// Install adds the assembled tree to parent. It exists so every command
// package shares the same constructor shape; the binary uses Execute.
func Install(parent *cobra.Command, svc review.Service, in io.Reader, out, term io.Writer, jsonDef bool, loadModels func() (coreconfig.Models, error)) {
	parent.AddCommand(New(svc, in, out, term, jsonDef, loadModels))
}

// Execute runs a command with explicit process streams and checkout location.
func Execute(ctx context.Context, args []string, dir string, input io.Reader, output, terminal io.Writer, version string) error {
	svc := review.Service{Repository: review.Repository{Dir: dir}}
	c := &Command{Service: svc, Input: input, Output: output, Terminal: terminal, JSON: display.WantsJSON(args)}
	root := c.build()
	root.SetArgs(args)
	root.SetIn(input)
	root.SetOut(output)
	root.SetErr(terminal)
	ctx, stop := process.InterruptContext(ctx)
	defer stop()
	err := fang.Execute(ctx, root, fang.WithVersion(version), fang.WithoutManpage(), fang.WithErrorHandler(func(w io.Writer, styles fang.Styles, err error) {
		if c.JSON {
			failed, _, _ := root.Find(args)
			if failed == nil {
				failed = root
			}
			c.outputError = display.WriteJSON(output, display.ErrorResult{Version: 1, Command: failed.Name(), Status: "error", Error: err.Error()})
			return
		}
		fang.DefaultErrorHandler(w, styles, err)
	}))
	return errors.Join(err, c.outputError)
}

// reviewCommitMessageHook keeps `timber review commit-msg` working for hooks
// that were installed before the command moved to `timber hooks commit-msg`.
func reviewCommitMessageHook(directory string) *cobra.Command {
	command := commitmsg.New(directory)
	command.Hidden = true
	return command
}
