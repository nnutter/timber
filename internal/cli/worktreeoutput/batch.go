package worktreeoutput

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/nnutter/timber/internal/display"
)

// BatchOperation applies a worktree operation in every selected repository
// and reports all outcomes, including failures.
func BatchOperation(output io.Writer, name string, repos []string, success, skipped string,
	operate func(repo string) (path string, alreadyDone bool, err error),
) error {
	table := display.NewOutputTable("Worktree", "Repo", "Result", "Details").BorderRow(true)
	failureStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	var failures int
	for _, repo := range repos {
		detail, alreadyDone, err := operate(repo)
		status := display.StatusStyle.Render(success)
		switch {
		case err != nil:
			status = failureStyle.Render("failed")
			detail = strings.TrimSpace(err.Error())
			failures++
		case alreadyDone:
			status = display.WarningStyle.Render("warning: " + skipped)
		}
		table.Row(name, repo, status, detail)
	}
	_, writeErr := fmt.Fprintln(output, table.String())
	if failures > 0 {
		// The table includes the per-repository errors.
		return errors.Join(fmt.Errorf("%d of %d worktree operations failed", failures, len(repos)), writeErr)
	}
	return writeErr
}
