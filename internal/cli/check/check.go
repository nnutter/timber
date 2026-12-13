// Package check provides the Git history validation command.
package check

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/nnutter/commitstack"

	"github.com/nnutter/timber/internal/process"
)

var unfinishedSubject = regexp.MustCompile(`(?i)^(?:(?:fixup|amend|reword|squash)!|(?:wip|todo|temp|tmp|draft)(?:[:\s]|$))`)

// New constructs the command that validates a range of commits.
func New(dir string) *cobra.Command {
	var ci bool
	command := &cobra.Command{
		Use:   "check [revision-range]",
		Short: "Check commit messages and fixup order in a Git history range",
		Long: "Check commit messages and fixup order in a Git history range. The range must be " +
			"<base>..<head> with the base an ancestor of the head. The default range is @{upstream}..HEAD." +
			" Each fixup must directly follow the stack of the commit it names.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			revision := "@{upstream}..HEAD"
			if len(args) != 0 {
				revision = args[0]
			}
			messages, err := readMessages(cmd.Context(), dir, revision)
			if err != nil {
				return err
			}
			return errors.Join(checkHistory(messages, ci), checkOrder(cmd.Context(), dir, revision))
		},
	}
	command.Flags().BoolVar(&ci, "ci", false, "Reject unfinished commit subjects")
	return command
}

func readMessages(ctx context.Context, dir, revision string) (string, error) {
	const format = "--format=%h%x00%s%x00%b%x00%(trailers:key=Change-Id,valueonly)%x00%(trailers)"
	git := process.Command(ctx, "git", "log", "--reverse", "-z", format, "--end-of-options", revision, "--")
	git.Dir = dir
	output, err := git.Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return "", fmt.Errorf("read Git range %q: %s", revision, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("read Git range %q: %w", revision, err)
	}
	return string(output), nil
}

// checkOrder reports fixups that cannot attach to their target because the
// target is not the newest stack.
func checkOrder(ctx context.Context, dir, revision string) error {
	view, err := commitstack.New(dir, nil).SnapshotRange(ctx, revision)
	if err != nil {
		return fmt.Errorf("read commit stacks in %q: %w", revision, err)
	}
	var failures []error
	for _, orphan := range view.Orphans {
		if orphan.Reason != commitstack.OrphanTargetOutOfOrder {
			continue
		}
		failures = append(failures, fmt.Errorf("%s %q: out-of-order fixup for %q", shortSHA(orphan.Commit), orphan.Subject, orphan.Specifier))
	}
	return errors.Join(failures...)
}

// shortSHA abbreviates a commit hash the way git prints it by default.
func shortSHA(commit string) string {
	const abbreviation = 7
	if len(commit) < abbreviation {
		return commit
	}
	return commit[:abbreviation]
}

func checkHistory(output string, ci bool) error {
	if output == "" {
		return nil
	}
	fields := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	const recordWidth = 5
	if len(fields)%recordWidth != 0 {
		return errors.New("unexpected Git history output")
	}
	var failures []error
	for i := 0; i < len(fields); i += recordWidth {
		if problems := checkMessage(fields[i+1], fields[i+2], fields[i+3], fields[i+4], ci); len(problems) != 0 {
			failures = append(failures, fmt.Errorf("%s %q: %s", fields[i], fields[i+1], strings.Join(problems, "; ")))
		}
	}
	return errors.Join(failures...)
}

func checkMessage(subject, body, changeID, trailers string, ci bool) []string {
	var problems []string
	if unfinishedSubject.MatchString(subject) {
		if ci {
			problems = append(problems, "unfinished commit subject")
		}
	} else {
		problems = checkMessageFormat(subject, body, trailers)
	}
	if strings.TrimSpace(changeID) == "" {
		problems = append(problems, "missing Change-Id trailer")
	}
	return problems
}

func checkMessageFormat(subject, body, trailers string) []string {
	var problems []string
	first, _ := utf8.DecodeRuneInString(subject)
	if !unicode.IsUpper(first) {
		problems = append(problems, "subject must start with a capital letter")
	}
	if strings.HasSuffix(subject, ".") {
		problems = append(problems, "subject must not end with a period")
	}
	if utf8.RuneCountInString(subject) > 100 {
		problems = append(problems, "subject exceeds 100 characters")
	}
	body = strings.TrimSuffix(strings.TrimSpace(body), strings.TrimSpace(trailers))
	for line := range strings.SplitSeq(body, "\n") {
		if utf8.RuneCountInString(line) > 72 {
			problems = append(problems, "body line exceeds 72 characters")
			break
		}
	}
	return problems
}
