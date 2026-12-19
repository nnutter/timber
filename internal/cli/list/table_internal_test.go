package list

import (
	"strings"
	"testing"

	"github.com/nnutter/timber/internal/timber"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/display"
)

func TestGroupListTableRowsAddsRuleAfterEverySecondWorktree(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name               string
		worktrees          []timber.ListWorktreeView
		groupedNames       []string
		horizontalRuleRows int
	}{
		{
			name: "odd number of worktrees",
			worktrees: []timber.ListWorktreeView{
				{Name: "one", Clean: true},
				{Name: "two", Clean: true},
				{Name: "three", Clean: true},
				{Name: "four", Clean: true},
				{Name: "five", Clean: true},
			},
			groupedNames:       []string{"one\ntwo", "three\nfour", "five"},
			horizontalRuleRows: 3,
		},
		{
			name: "even number of worktrees",
			worktrees: []timber.ListWorktreeView{
				{Name: "one", Clean: true},
				{Name: "two", Clean: true},
				{Name: "three", Clean: true},
				{Name: "four", Clean: true},
			},
			groupedNames:       []string{"one\ntwo", "three\nfour"},
			horizontalRuleRows: 2,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			rows := groupListTableRows(testCase.worktrees, newListStatusFormatter(testCase.worktrees), false, true, true, false, true)
			require.Len(t, rows, len(testCase.groupedNames))
			for index, names := range testCase.groupedNames {
				assert.Equal(t, names, rows[index][0])
			}

			tableView := display.NewOutputTable("Name", "Repo", "Status", "Todo", "Review", "Commit", "Dirty").BorderRow(true)
			tableView.Rows(rows...)
			tableOutput := dottedListRowRules(tableView.String())
			assert.Equal(t, testCase.horizontalRuleRows, strings.Count(tableOutput, "├"))
			assert.Equal(t, 1, strings.Count(tableOutput, "├─"))
			assert.Equal(t, testCase.horizontalRuleRows-1, strings.Count(tableOutput, "├┈"))
		})
	}
}

func TestGroupListTableRowsIncludesPullRequestColumnWhenEnabled(t *testing.T) {
	t.Parallel()
	worktrees := []timber.ListWorktreeView{
		{Name: "one", Clean: true, PullRequest: "#42 ✓"},
		{Name: "two", Clean: true},
	}

	rows := groupListTableRows(worktrees, newListStatusFormatter(worktrees), true, true, true, false, true)
	require.Len(t, rows, 1)
	assert.Equal(t, "#42 ✓\n", rows[0][7])

	rows = groupListTableRows(worktrees, newListStatusFormatter(worktrees), false, true, true, false, true)
	require.Len(t, rows, 1)
	assert.Len(t, rows[0], 7)
}

func TestFormatDirtyStatusColorsTrueYellow(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "clean", formatDirtyStatus(true))
	assert.Equal(t, display.WarningStyle.Render("dirty"), formatDirtyStatus(false))
}
