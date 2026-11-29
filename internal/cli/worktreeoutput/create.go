package worktreeoutput

import (
	"fmt"
	"io"
)

// ReportCreated writes the worktree creation status.
func ReportCreated(output io.Writer, renderStatus func(string) string, path string) error {
	_, err := fmt.Fprintf(output, "%s\n", renderStatus("created "+path))
	return err
}
