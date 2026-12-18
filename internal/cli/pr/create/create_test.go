package create_test

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/cli/pr/create"

	"github.com/nnutter/timber/internal/timber"
)

func TestCreatePassesFlagsAndReportsURL(t *testing.T) {
	var raw string
	var draft create.Draft
	command := create.New(create.Dependencies{
		Create: func(_ context.Context, _ io.Reader, selector string, given create.Draft) (string, error) {
			raw = selector
			draft = given
			return "https://github.com/owner/timber/pull/7", nil
		},
		Complete: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveDefault
		},
	})
	command.SetArgs([]string{"feature/pull@owner/timber", "--title", "Add login", "--body", "Body text", "--base", "develop", "--draft"})
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)

	require.NoError(t, command.Execute())
	assert.Equal(t, "https://github.com/owner/timber/pull/7\n", stdout.String())
	assert.Empty(t, stderr.String())
	assert.Equal(t, "feature/pull@owner/timber", raw)
	assert.Equal(t, create.Draft{Title: "Add login", Body: "Body text", Base: "develop", Draft: true}, draft)
}

func TestCreateRequiresTitle(t *testing.T) {
	command := create.New(create.Dependencies{
		Create: func(context.Context, io.Reader, string, create.Draft) (string, error) {
			require.Fail(t, "create must not run without a title")
			return "", nil
		},
		Complete: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveDefault
		},
	})
	command.SetArgs([]string{"feature/pull@owner/timber"})

	err := command.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "title")
}

func TestCreatePassesAutoMergeFlags(t *testing.T) {
	var draft create.Draft
	command := create.New(create.Dependencies{
		Create: func(_ context.Context, _ io.Reader, _ string, given create.Draft) (string, error) {
			draft = given
			return "https://github.com/owner/timber/pull/7", nil
		},
		Complete: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveDefault
		},
	})
	command.SetArgs([]string{"--title", "Add auto-merge", "--auto-merge", "--merge-method", "squash"})
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)

	require.NoError(t, command.Execute())
	assert.Equal(t, "https://github.com/owner/timber/pull/7\n", stdout.String())
	assert.Empty(t, stderr.String())
	assert.Equal(t, create.Draft{Title: "Add auto-merge", AutoMerge: true, MergeMethod: timber.PullRequestSquashMerge{}}, draft)
}

func TestCreateRejectsInvalidAutoMergeFlags(t *testing.T) {
	for _, test := range []struct {
		name        string
		args        []string
		errContains string
	}{
		{
			name:        "draft with auto-merge",
			args:        []string{"--title", "Add auto-merge", "--draft", "--auto-merge"},
			errContains: "auto-merge",
		},
		{
			name:        "merge-method without auto-merge",
			args:        []string{"--title", "Add auto-merge", "--merge-method", "squash"},
			errContains: "--auto-merge",
		},
		{
			name:        "unknown merge-method",
			args:        []string{"--title", "Add auto-merge", "--auto-merge", "--merge-method", "fast-forward"},
			errContains: "invalid merge method",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := create.New(create.Dependencies{
				Create: func(context.Context, io.Reader, string, create.Draft) (string, error) {
					require.Fail(t, "create must not run with invalid flags")
					return "", nil
				},
				Complete: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
					return nil, cobra.ShellCompDirectiveDefault
				},
			})
			command.SetArgs(test.args)
			command.SetOut(&bytes.Buffer{})
			command.SetErr(&bytes.Buffer{})

			err := command.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.errContains)
		})
	}
}

func TestCreateCompletesMergeMethodFlag(t *testing.T) {
	root := &cobra.Command{Use: "pr"}
	root.AddCommand(create.New(create.Dependencies{
		Create: func(context.Context, io.Reader, string, create.Draft) (string, error) {
			return "", nil
		},
		Complete: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveDefault
		},
	}))

	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"__complete", "create", "--merge-method", "s"})

	require.NoError(t, root.Execute())
	assert.Contains(t, stdout.String(), "squash\n")
	assert.NotContains(t, stdout.String(), "merge\n")
	assert.NotContains(t, stdout.String(), "rebase\n")
}
