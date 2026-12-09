// Package create exposes `timber pr create`.
package create

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nnutter/timber/internal/timber"
)

// mergeMethodValue implements pflag.Value for --merge-method.
type mergeMethodValue struct {
	method timber.PullRequestMergeMethod
}

func (x *mergeMethodValue) Set(value string) error {
	method, err := timber.ParsePullRequestMergeMethod(value)
	if err != nil {
		return err
	}
	x.method = method
	return nil
}

func (x *mergeMethodValue) String() string {
	if x.method == nil {
		return ""
	}
	return x.method.String()
}

func (x *mergeMethodValue) Type() string { return "method" }

func completeMergeMethod(_ *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
	var values []string
	for _, method := range timber.PullRequestMergeMethods() {
		name := method.String()
		if strings.HasPrefix(name, prefix) {
			values = append(values, name)
		}
	}
	return values, cobra.ShellCompDirectiveNoFileComp
}

// Draft holds the pull request values given on the command line.
type Draft struct {
	Title       string
	Body        string
	Base        string
	Draft       bool
	AutoMerge   bool
	MergeMethod timber.PullRequestMergeMethod
}

// Dependencies connects the create command to pull request creation.
type Dependencies struct {
	Create   func(context.Context, io.Reader, string, Draft) (string, error)
	Complete func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)
}

// New constructs the command that opens a pull request for a worktree.
func New(deps Dependencies) *cobra.Command {
	var draft Draft
	var mergeMethod mergeMethodValue
	command := &cobra.Command{
		Use:               "create <name[@repo]>",
		Short:             "Create a GitHub pull request for a managed worktree",
		Args:              cobra.MaximumNArgs(1),
		RunE:              run(deps, &draft, &mergeMethod),
		ValidArgsFunction: deps.Complete,
	}
	command.Flags().StringVar(&draft.Title, "title", "", "Pull request title")
	command.Flags().StringVar(&draft.Body, "body", "", "Pull request description")
	command.Flags().StringVar(&draft.Base, "base", "", "Branch to merge into (default: the branch's upstream)")
	command.Flags().BoolVar(&draft.Draft, "draft", false, "Open the pull request as a draft")
	command.Flags().BoolVar(&draft.AutoMerge, "auto-merge", false, "Enable GitHub auto-merge after opening the pull request")
	command.Flags().Var(&mergeMethod, "merge-method", "Merge strategy for --auto-merge: merge, squash, or rebase (default: repository setting)")
	command.MarkFlagsMutuallyExclusive("draft", "auto-merge")
	if err := command.RegisterFlagCompletionFunc("merge-method", completeMergeMethod); err != nil {
		panic(err)
	}
	// A pull request without a title is never useful, so ask for one rather
	// than letting GitHub reject the request.
	if err := command.MarkFlagRequired("title"); err != nil {
		panic(err)
	}
	return command
}

func run(deps Dependencies, draft *Draft, mergeMethod *mergeMethodValue) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		callDraft := *draft
		callDraft.MergeMethod = mergeMethod.method
		if err := validateFlags(callDraft); err != nil {
			return err
		}
		var raw string
		if len(args) == 1 {
			raw = args[0]
		}
		url, err := deps.Create(command.Context(), command.InOrStdin(), raw, callDraft)
		if err != nil {
			return err
		}
		// The URL is the machine-readable result, so it stays plain on stdout.
		_, err = fmt.Fprintln(command.OutOrStdout(), url)
		return err
	}
}

func validateFlags(draft Draft) error {
	if draft.MergeMethod == nil {
		return nil
	}
	if !draft.AutoMerge {
		return fmt.Errorf("--merge-method requires --auto-merge")
	}
	return nil
}
