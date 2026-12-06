// Package worktreeoutput renders messages shared by worktree commands.
package worktreeoutput

import (
	"fmt"
	"io"
	"os"
	"strings"
)

const maxReportedObservedBranches = 3

// FormatObservedOn summarizes other branches where a removed commit was observed.
func FormatObservedOn(branches []string) string {
	if len(branches) == 0 {
		return ""
	}
	if len(branches) <= maxReportedObservedBranches {
		return "also on " + strings.Join(branches, ", ")
	}
	remaining := len(branches) - maxReportedObservedBranches
	return fmt.Sprintf("also on %s, +%d more", strings.Join(branches[:maxReportedObservedBranches], ", "), remaining)
}

// ReportRemoval writes the messages for a removed worktree.
func ReportRemoval(output io.Writer, renderStatus, renderWarning func(string) string, name, shortHash, path string, removingCurrentDirectory bool, observedOn ...string) error {
	if _, err := os.Stat(path); err == nil {
		if _, writeErr := fmt.Fprintf(output, "%s\n", renderWarning("warning: worktree directory still exists: "+path)); writeErr != nil {
			return writeErr
		}
	}
	message := fmt.Sprintf("removed %s at %s", name, shortHash)
	if summary := FormatObservedOn(observedOn); summary != "" {
		message += " (" + summary + ")"
	}
	if _, err := fmt.Fprintf(output, "%s\n", renderStatus(message)); err != nil {
		return err
	}
	if removingCurrentDirectory {
		_, err := fmt.Fprintf(output, "%s\n", renderWarning("current directory was removed"))
		return err
	}
	return nil
}
