// Package stackview exposes `timber stack view`.
package stackview

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/timber"
)

// Dependencies connects the view CLI to reading the active stack.
type Dependencies struct {
	View func(ctx context.Context) (timber.StackView, error)
}

// New constructs the command that renders the active stack as a table.
func New(deps Dependencies) *cobra.Command {
	return &cobra.Command{
		Use:   "view",
		Short: "Show the active stack as a table",
		Args:  cobra.NoArgs,
		RunE:  run(deps),
	}
}

func run(deps Dependencies) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, _ []string) error {
		view, err := deps.View(command.Context())
		if err != nil {
			return err
		}
		tableView := display.NewOutputTable("Branch", "Base", "Head", "Status", "PR")
		for i, branch := range view.Branches {
			base := view.Trunk
			if i > 0 {
				base = view.Branches[i-1].Name
			}
			tableView.Row(
				formatBranchName(branch),
				base,
				shortSHA(branch.Head),
				formatBranchStatus(branch),
				formatBranchPR(branch.PR),
			)
		}
		_, err = fmt.Fprintln(command.OutOrStdout(), tableView.String())
		return err
	}
}

func formatBranchName(branch timber.StackViewBranch) string {
	if branch.IsCurrent {
		return "* " + branch.Name
	}
	return "  " + branch.Name
}

func shortSHA(sha string) string {
	if sha == "" {
		return "-"
	}
	if len(sha) <= 7 {
		return sha
	}
	return sha[:7]
}

func formatBranchStatus(branch timber.StackViewBranch) string {
	var parts []string
	if branch.IsMerged {
		parts = append(parts, "merged")
	}
	if branch.IsQueued {
		parts = append(parts, "queued")
	}
	if branch.NeedsRebase {
		parts = append(parts, "needs rebase")
	}
	if len(parts) == 0 {
		return "ok"
	}
	return strings.Join(parts, ", ")
}

func formatBranchPR(pr *timber.StackViewPR) string {
	if pr == nil {
		return "-"
	}
	if pr.State == "" {
		return fmt.Sprintf("#%d", pr.Number)
	}
	return fmt.Sprintf("#%d (%s)", pr.Number, pr.State)
}
