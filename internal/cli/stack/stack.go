// Package stack assembles the GitHub PR stack commands.
package stack

import "github.com/spf13/cobra"

// New assembles the stack command tree.
func New(commands ...*cobra.Command) *cobra.Command {
	command := &cobra.Command{
		Use:   "stack",
		Short: "Manage stacked Git worktrees backed by gh stack",
	}
	command.AddCommand(commands...)
	return command
}
