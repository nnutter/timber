package todo_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber/todo"
)

func TestPruneCompleted(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		contents string
		pruned   string
		removed  []string
		kept     []string
	}{
		{
			name:     "removes flat completed items",
			contents: "# TODOs\n\n- [x] Done\n- [ ] Open\n- [X] Also done\n",
			pruned:   "# TODOs\n\n- [ ] Open\n",
			removed:  []string{"Done", "Also done"},
		},
		{
			name:     "removes completed subtree with notes",
			contents: "- [x] PR: Foo\n  - [x] Commit A\n  - [x] Commit B\n    - note for B\n- [ ] PR: Bar\n",
			pruned:   "- [ ] PR: Bar\n",
			removed:  []string{"PR: Foo", "Commit A", "Commit B"},
		},
		{
			name:     "keeps completed item with open child",
			contents: "- [x] Parent\n  - [ ] Open child\n  - [x] Done child\n",
			pruned:   "- [x] Parent\n  - [ ] Open child\n",
			removed:  []string{"Done child"},
			kept:     []string{"Parent"},
		},
		{
			name:     "keeps completed item with open grandchild",
			contents: "- [x] Parent\n  - [x] Child\n    - [ ] Open grandchild\n",
			pruned:   "- [x] Parent\n  - [x] Child\n    - [ ] Open grandchild\n",
			kept:     []string{"Parent", "Child"},
		},
		{
			name:     "keeps separator before next item",
			contents: "- [x] Done\n\n- [ ] Open\n",
			pruned:   "\n- [ ] Open\n",
			removed:  []string{"Done"},
		},
		{
			name:     "open item after blank line still belongs to parent",
			contents: "- [x] Parent\n\n  - [ ] Open child\n",
			pruned:   "- [x] Parent\n\n  - [ ] Open child\n",
			kept:     []string{"Parent"},
		},
		{
			name:     "leaves line with parent indentation in place",
			contents: "- [x] Done\nNote at top level\n",
			pruned:   "Note at top level\n",
			removed:  []string{"Done"},
		},
		{
			name:     "preserves carriage returns",
			contents: "- [x] Done\r\n- [ ] Open\r\n",
			pruned:   "- [ ] Open\r\n",
			removed:  []string{"Done"},
		},
		{
			name:     "preserves missing trailing newline",
			contents: "- [ ] Open\n- [x] Done",
			pruned:   "- [ ] Open\n",
			removed:  []string{"Done"},
		},
		{
			name:     "removes the only item",
			contents: "- [x] Done",
			pruned:   "",
			removed:  []string{"Done"},
		},
		{
			name:     "removes tab-indented subtree",
			contents: "- [x] Parent\n\t- [x] Child\n",
			pruned:   "",
			removed:  []string{"Parent", "Child"},
		},
		{
			name:     "leaves a list without checkboxes",
			contents: "# TODOs\n\n- plain bullet\n---\n",
			pruned:   "# TODOs\n\n- plain bullet\n---\n",
		},
		{
			name:     "leaves an empty list",
			contents: "",
			pruned:   "",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			pruned, outcome := todo.PruneCompleted(testCase.contents)

			assert.Equal(t, testCase.pruned, pruned)
			assert.Equal(t, testCase.removed, titles(outcome.Removed))
			assert.Equal(t, testCase.kept, titles(outcome.Kept))
		})
	}
}

func TestPruneCompletedRecordsLineNumbers(t *testing.T) {
	t.Parallel()

	_, outcome := todo.PruneCompleted("# TODOs\n\n- [x] Done\n  - [x] Child\n")

	require.Len(t, outcome.Removed, 2)
	assert.Equal(t, 3, outcome.Removed[0].ID)
	assert.Equal(t, 4, outcome.Removed[1].ID)
	assert.Equal(t, 2, outcome.Removed[1].Indent)
}

func TestPruneCompletedIsIdempotent(t *testing.T) {
	t.Parallel()

	const contents = "- [x] Done\n  - [x] Child\n- [ ] Open\n"
	pruned, _ := todo.PruneCompleted(contents)
	again, outcome := todo.PruneCompleted(pruned)

	assert.Equal(t, pruned, again)
	assert.Empty(t, outcome.Removed)
}

func titles(entries []todo.Entry) []string {
	var result []string
	for _, entry := range entries {
		result = append(result, entry.Title)
	}
	return result
}
