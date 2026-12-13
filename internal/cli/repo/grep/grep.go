// Package grep provides the repository grep command.
package grep

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/timber"
)

// Dependencies connects the repo grep CLI to the application operation.
type Dependencies struct {
	Grep          func(context.Context, timber.RepoGrepOptions, timber.RepoGrepReporters) error
	CompleteRepos func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
	RenderWarning func(string) string
}

// New constructs the command that searches registered repositories at
// origin/HEAD with git grep.
func New(deps Dependencies) *cobra.Command {
	var options flagOptions
	command := &cobra.Command{
		Use:   "grep [<pattern>] [--] [<pathspec>...]",
		Short: "Search file content in registered repositories at origin/HEAD",
		Args:  cobra.ArbitraryArgs,
		RunE:  run(deps, &options),
		ValidArgsFunction: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			// Pathspecs name files in the repository, not on the local disk.
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}
	command.Flags().StringArrayVarP(&options.patterns, "regexp", "e", nil, "Pattern to search for (repeatable)")
	command.Flags().BoolVarP(&options.ignoreCase, "ignore-case", "i", false, "Match without regard to case")
	command.Flags().BoolVarP(&options.extendedRegexp, "extended-regexp", "E", false, "Use extended regular expressions")
	command.Flags().BoolVarP(&options.fixedStrings, "fixed-strings", "F", false, "Treat patterns as literal strings")
	command.Flags().BoolVarP(&options.wordRegexp, "word-regexp", "w", false, "Match whole words only")
	command.Flags().BoolVarP(&options.invertMatch, "invert-match", "v", false, "Select lines that do not match")
	command.Flags().BoolVarP(&options.filesWithMatches, "files-with-matches", "l", false, "Print only paths with matches")
	command.Flags().BoolVarP(&options.lineNumbers, "line-number", "n", false, "Include line numbers")
	command.Flags().BoolVar(&options.which, "which", false, "Print only the names of repositories with matches")
	command.Flags().StringArrayVar(&options.repos, "repo", nil, "Search only this repository (repeatable)")
	command.Flags().BoolVar(&options.fetch, "fetch", false, "Fetch origin before searching")
	command.MarkFlagsMutuallyExclusive("fixed-strings", "extended-regexp")
	command.MarkFlagsMutuallyExclusive("which", "files-with-matches")
	command.MarkFlagsMutuallyExclusive("which", "line-number")
	if err := command.RegisterFlagCompletionFunc("repo", deps.CompleteRepos); err != nil {
		panic(err)
	}
	return command
}

// flagOptions holds the flags of one repo grep invocation.
type flagOptions struct {
	patterns         []string
	repos            []string
	ignoreCase       bool
	extendedRegexp   bool
	fixedStrings     bool
	wordRegexp       bool
	invertMatch      bool
	filesWithMatches bool
	lineNumbers      bool
	which            bool
	fetch            bool
}

func run(deps Dependencies, options *flagOptions) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		patterns := options.patterns
		pathspecs := args
		if len(patterns) == 0 {
			if len(args) == 0 {
				return errors.New("a pattern or -e is required")
			}
			patterns = []string{args[0]}
			pathspecs = args[1:]
		}

		reporters := timber.RepoGrepReporters{
			Match: matchReporter(command.OutOrStdout(), options),
			Warning: func(err error) error {
				_, writeErr := fmt.Fprintln(command.ErrOrStderr(), deps.RenderWarning(fmt.Sprintf("warning: %v; skipped", err)))
				return writeErr
			},
		}
		return deps.Grep(command.Context(), timber.RepoGrepOptions{
			Repos:            options.repos,
			Patterns:         patterns,
			Pathspecs:        pathspecs,
			IgnoreCase:       options.ignoreCase,
			ExtendedRegexp:   options.extendedRegexp,
			FixedStrings:     options.fixedStrings,
			WordRegexp:       options.wordRegexp,
			InvertMatch:      options.invertMatch,
			FilesWithMatches: options.filesWithMatches,
			LineNumbers:      options.lineNumbers,
			Fetch:            options.fetch,
		}, reporters)
	}
}

func matchReporter(output io.Writer, options *flagOptions) func(timber.RepoGrepMatch) error {
	seen := make(map[string]struct{})
	return func(match timber.RepoGrepMatch) error {
		if !options.which {
			return writeMatch(output, options, match)
		}
		if _, found := seen[match.Repo]; found {
			return nil
		}
		seen[match.Repo] = struct{}{}
		_, err := fmt.Fprintln(output, match.Repo)
		return err
	}
}

func writeMatch(output io.Writer, options *flagOptions, match timber.RepoGrepMatch) error {
	var err error
	switch {
	case options.filesWithMatches:
		_, err = fmt.Fprintf(output, "%s:%s\n", match.Repo, match.Path)
	case options.lineNumbers:
		_, err = fmt.Fprintf(output, "%s:%s:%d:%s\n", match.Repo, match.Path, match.Line, match.Text)
	default:
		_, err = fmt.Fprintf(output, "%s:%s:%s\n", match.Repo, match.Path, match.Text)
	}
	return err
}
