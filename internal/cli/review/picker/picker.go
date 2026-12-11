// Package picker shows review stacks in a terminal UI so the user can
// select one stack to review with tuicr.
package picker

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/nnutter/timber/internal/cli/review/commits"
	"github.com/nnutter/timber/internal/cli/review/display"
	"github.com/nnutter/timber/internal/terminal"
	"github.com/nnutter/timber/internal/timber/review"
)

// Action is the outcome the user chose in the picker.
type Action int

// Actions the picker can return.
const (
	ActionQuit Action = iota
	ActionReview
	ActionRefresh
)

// PickFunc shows result and returns the chosen entry and action.
// The bool-free ActionQuit covers esc, q, and ctrl+c.
type PickFunc func(context.Context, io.Reader, io.Writer, review.Result) (review.Entry, Action, error)

// ReviewFunc launches tuicr for the stack containing tip.
type ReviewFunc func(context.Context, string) (review.Result, error)

// StatusFunc loads the current stacks and review states.
type StatusFunc func(context.Context) (review.Result, error)

// Command houses the picker loop inputs.
type Command struct {
	Service     review.Service
	Input       io.Reader
	Output      io.Writer
	Terminal    io.Writer
	Interactive func(io.Reader) bool
	Status      StatusFunc
	Pick        PickFunc
	Review      ReviewFunc
}

// New builds the picker command for svc.
func New(svc review.Service, in io.Reader, out, term io.Writer) *Command {
	return &Command{Service: svc, Input: in, Output: out, Terminal: term}
}

// Run shows the picker until the user quits. Selecting a stack reviews
// it with tuicr, prints the result, then reloads status and shows the
// picker again. Refresh reloads status without reviewing.
func (c *Command) Run(ctx context.Context) error {
	if !c.isInteractive() {
		return errors.New("timber review needs a terminal; use timber review status or timber review commits <commit>")
	}
	for {
		result, err := c.statusFunc()(ctx)
		if err != nil {
			return err
		}
		// The picker draws on the terminal (stderr) so stdout stays
		// reserved for the printed review result between picker runs.
		entry, action, err := c.pickFunc()(ctx, c.Input, c.Terminal, result)
		if err != nil {
			return err
		}
		switch action {
		case ActionReview:
			if err := c.reviewSelected(ctx, entry); err != nil {
				return err
			}
		case ActionRefresh:
			continue
		default:
			return nil
		}
	}
}

func (c *Command) isInteractive() bool {
	interactive := c.Interactive
	if interactive == nil {
		interactive = terminal.IsInteractive
	}
	return interactive(unwrapReader(c.Input))
}

func (c *Command) pickFunc() PickFunc {
	if c.Pick != nil {
		return c.Pick
	}
	return RunPicker
}

func (c *Command) reviewFunc() ReviewFunc {
	if c.Review != nil {
		return c.Review
	}
	return func(ctx context.Context, tip string) (review.Result, error) {
		return commits.Review(ctx, c.Service, c.Input, c.Terminal, review.ReviewOptions{Stack: tip})
	}
}

func (c *Command) reviewSelected(ctx context.Context, entry review.Entry) error {
	if entry.Stack.Tip == "" {
		return fmt.Errorf("selected stack has no tip commit")
	}
	reviewed, err := c.reviewFunc()(ctx, entry.Stack.Tip)
	if err != nil {
		return err
	}
	return display.Write(c.Output, false, reviewed, false)
}

func (c *Command) statusFunc() StatusFunc {
	if c.Status != nil {
		return c.Status
	}
	return func(ctx context.Context) (review.Result, error) {
		return c.Service.Status(ctx, false)
	}
}

func unwrapReader(input io.Reader) io.Reader {
	if wrapped, ok := input.(interface{ UnwrapReader() io.Reader }); ok {
		return wrapped.UnwrapReader()
	}
	return input
}

func unwrapWriter(output io.Writer) io.Writer {
	if wrapped, ok := output.(interface{ UnwrapWriter() io.Writer }); ok {
		return wrapped.UnwrapWriter()
	}
	return output
}
