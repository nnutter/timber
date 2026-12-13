package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckReportsInvalidCommitsInTheSelectedRange(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	repository := resolvedTempDir(t)
	runGitCommand(t, repository, "init", "-b", "main")
	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "Not part of the range")
	runGitCommand(t, repository, "branch", "base")
	runGitCommand(t, repository, "branch", "--set-upstream-to", "base")
	const valid = "Add a valid commit\n\nChange-Id: I0000000000000000000000000000000000000000"
	runGitCommand(t, repository, "commit", "--allow-empty", "-m", valid)
	result := runTimberFromWithRuntime(t, runtime, repository, "check")
	require.NoError(t, result.err, result.stderr)

	for _, subject := range []string{"fixup! Add a valid commit", "amend! Update the commit", "reword! Rename the commit", "TODO review this.", "WIP: update", "Temp: " + strings.Repeat("a", 95)} {
		runGitCommand(t, repository, "commit", "--allow-empty", "-m", subject, "-m", strings.Repeat("b", 73))
	}
	result = runTimberFromWithRuntime(t, runtime, repository, "check", "--ci", "base..HEAD")
	require.Error(t, result.err)
	message := result.err.Error()
	for _, expected := range []string{"fixup!", "amend!", "reword!", "TODO", "WIP:", "Temp:", "unfinished", "Change-Id"} {
		assert.Contains(t, message, expected)
	}
	for _, format := range []string{"capital letter", "period", "100 characters", "72 characters"} {
		assert.NotContains(t, message, format)
	}
	assert.NotContains(t, message, "Not part of the range")

	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "lowercase "+strings.Repeat("a", 95)+".",
		"-m", strings.Repeat("b", 73), "-m", "Change-Id: I1111111111111111111111111111111111111111")
	result = runTimberFromWithRuntime(t, runtime, repository, "check", "HEAD^..HEAD")
	require.Error(t, result.err)
	for _, format := range []string{"capital letter", "period", "100 characters", "72 characters"} {
		assert.Contains(t, result.err.Error(), format)
	}
}

func TestCheckReportsOutOfOrderFixups(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	repository := resolvedTempDir(t)
	runGitCommand(t, repository, "init", "-b", "main")
	changes := 0
	commit := func(subject string) {
		changes++
		runGitCommand(t, repository, "commit", "--allow-empty", "-m", subject, "-m", fmt.Sprintf("Change-Id: I%040d", changes))
	}
	commit("Add the base")
	runGitCommand(t, repository, "branch", "base")
	commit("Add the login form")
	commit("fixup! Add the login form")
	commit("Add the logout form")

	result := runTimberFromWithRuntime(t, runtime, repository, "check", "base..HEAD")
	require.NoError(t, result.err, result.stderr)

	commit("fixup! Add the login form")
	result = runTimberFromWithRuntime(t, runtime, repository, "check", "base..HEAD")
	require.Error(t, result.err)
	message := result.err.Error()
	assert.Contains(t, message, "out-of-order fixup")
	assert.Contains(t, message, `"fixup! Add the login form"`)
	assert.Contains(t, message, `"Add the login form"`)
}

func TestCheckReportsOutOfOrderFixupsOnADetachedHEAD(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	repository := resolvedTempDir(t)
	runGitCommand(t, repository, "init", "-b", "main")
	changes := 0
	commit := func(subject string) {
		changes++
		runGitCommand(t, repository, "commit", "--allow-empty", "-m", subject, "-m", fmt.Sprintf("Change-Id: I%040d", changes))
	}
	commit("Add the base")
	runGitCommand(t, repository, "branch", "base")
	commit("Add the login form")
	commit("Add the logout form")
	commit("fixup! Add the login form")
	runGitCommand(t, repository, "checkout", "--detach")

	result := runTimberFromWithRuntime(t, runtime, repository, "check", "base..HEAD")
	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), "out-of-order fixup")
}

func TestCheckIgnoresFixupsForCommitsOutsideTheRange(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	repository := resolvedTempDir(t)
	runGitCommand(t, repository, "init", "-b", "main")
	const first = "Change-Id: I0000000000000000000000000000000000000001"
	const second = "Change-Id: I0000000000000000000000000000000000000002"
	const third = "Change-Id: I0000000000000000000000000000000000000003"
	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "Add the base", "-m", first)
	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "Add the login form", "-m", second)
	runGitCommand(t, repository, "branch", "base")
	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "fixup! Add the login form", "-m", third)

	result := runTimberFromWithRuntime(t, runtime, repository, "check", "base..HEAD")
	require.NoError(t, result.err, result.stderr)
}

func TestCheckAllowsUnfinishedSubjectsWithoutCI(t *testing.T) {
	t.Parallel()
	runtime := testRuntime(t)
	repository := resolvedTempDir(t)
	runGitCommand(t, repository, "init", "-b", "main")
	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "Base commit")
	runGitCommand(t, repository, "branch", "base")
	runGitCommand(t, repository, "branch", "--set-upstream-to", "base")

	for i, subject := range []string{
		"fixup! Base commit",
		"amend! Base commit",
		"reword! Base commit",
		"squash! Base commit",
		"WIP: work in progress",
		"TODO finish this.",
	} {
		runGitCommand(t, repository, "commit", "--allow-empty", "-m", subject, "-m", fmt.Sprintf("Change-Id: I%040d", i+1))
	}

	result := runTimberFromWithRuntime(t, runtime, repository, "check")
	require.NoError(t, result.err, result.stderr)

	result = runTimberFromWithRuntime(t, runtime, repository, "check", "--ci")
	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), "unfinished commit subject")

	runGitCommand(t, repository, "commit", "--allow-empty", "-m", "fixup! Missing trailer")
	result = runTimberFromWithRuntime(t, runtime, repository, "check", "HEAD^..HEAD")
	require.Error(t, result.err)
	assert.Contains(t, result.err.Error(), "missing Change-Id trailer")
	assert.NotContains(t, result.err.Error(), "unfinished commit subject")
}
