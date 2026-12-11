package picker

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber/review"
)

func stackEntry(subject, status string, seed int) review.Entry {
	sha := strings.Repeat(string(rune('a'+seed)), 40)
	return review.Entry{
		Status: status,
		Stack: review.Stack{
			Commits: []string{sha},
			Tip:     sha,
			Subject: subject,
		},
	}
}

func pickerResult(entries []review.Entry) review.Result {
	return review.Result{
		View:    review.Snapshot{Branch: "feature", Target: "main"},
		Entries: entries,
	}
}

func pressKeys(t *testing.T, model tea.Model, keys ...tea.KeyPressMsg) tea.Model {
	t.Helper()
	for _, key := range keys {
		next, _ := model.Update(key)
		model = next
	}
	return model
}

func TestModelStartsOnFirstStackNeedingReview(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		entries []review.Entry
		want    int
	}{
		{
			name: "skips approved stacks",
			entries: []review.Entry{
				stackEntry("Approved feature", "approved", 0),
				stackEntry("Pending feature", "needs_review", 1),
				stackEntry("Feedback feature", "feedback", 2),
			},
			want: 1,
		},
		{
			name: "all approved stays on first row",
			entries: []review.Entry{
				stackEntry("Approved feature", "approved", 0),
				stackEntry("Also approved", "approved", 1),
			},
			want: 0,
		},
		{name: "empty has no cursor row", want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			model := newModel(pickerResult(test.entries))
			assert.Equal(t, test.want, model.cursor)
		})
	}
}

func TestModelNavigationMovesAndClamps(t *testing.T) {
	t.Parallel()
	entries := []review.Entry{
		stackEntry("One", "approved", 0),
		stackEntry("Two", "needs_review", 1),
		stackEntry("Three", "needs_review", 2),
		stackEntry("Four", "needs_review", 3),
	}
	down := tea.KeyPressMsg{Code: 'j', Text: "j"}
	up := tea.KeyPressMsg{Code: tea.KeyUp}
	for _, test := range []struct {
		name string
		keys []tea.KeyPressMsg
		want int
	}{
		{name: "down key", keys: []tea.KeyPressMsg{{Code: tea.KeyDown}}, want: 2},
		{name: "j key", keys: []tea.KeyPressMsg{down}, want: 2},
		{name: "up key at pending row", keys: []tea.KeyPressMsg{up}, want: 0},
		{name: "down clamps at last row", keys: []tea.KeyPressMsg{down, down, down, down}, want: 3},
		{name: "up clamps at first row", keys: []tea.KeyPressMsg{{Code: tea.KeyHome}, up}, want: 0},
		{name: "end", keys: []tea.KeyPressMsg{{Code: tea.KeyEnd}}, want: 3},
		{name: "home", keys: []tea.KeyPressMsg{{Code: tea.KeyEnd}, {Code: tea.KeyHome}}, want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			opened := pressKeys(t, newModel(pickerResult(entries)), test.keys...)
			model, ok := opened.(*model)
			require.True(t, ok)
			assert.Equal(t, test.want, model.cursor)
		})
	}
}

func TestModelEnterSelectsTheCursorStack(t *testing.T) {
	t.Parallel()
	entries := []review.Entry{
		stackEntry("One", "needs_review", 0),
		stackEntry("Two", "needs_review", 1),
	}
	opened := pressKeys(t, newModel(pickerResult(entries)), tea.KeyPressMsg{Code: tea.KeyDown})

	next, command := opened.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model, ok := next.(*model)
	require.True(t, ok)
	assert.Equal(t, ActionReview, model.action)
	assert.Equal(t, entries[1], model.selected)
	require.NotNil(t, command)
	_, quit := command().(tea.QuitMsg)
	assert.True(t, quit)
}

func TestModelQuitAndRefreshKeysLeaveThePicker(t *testing.T) {
	t.Parallel()
	entries := []review.Entry{stackEntry("One", "needs_review", 0)}
	for _, test := range []struct {
		name string
		key  tea.KeyPressMsg
		want Action
	}{
		{name: "q", key: tea.KeyPressMsg{Code: 'q', Text: "q"}, want: ActionQuit},
		{name: "esc", key: tea.KeyPressMsg{Code: tea.KeyEscape}, want: ActionQuit},
		{name: "ctrl+c", key: tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}, want: ActionQuit},
		{name: "r refreshes", key: tea.KeyPressMsg{Code: 'r', Text: "r"}, want: ActionRefresh},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			next, command := newModel(pickerResult(entries)).Update(test.key)
			model, ok := next.(*model)
			require.True(t, ok)
			assert.Equal(t, test.want, model.action)
			require.NotNil(t, command)
			_, quit := command().(tea.QuitMsg)
			assert.True(t, quit)
		})
	}
}

func TestModelViewShowsStacksAndKeepsCursorVisible(t *testing.T) {
	t.Parallel()
	entries := make([]review.Entry, 0, 6)
	for i := range 6 {
		entries = append(entries, stackEntry("Feature "+string(rune('A'+i)), "needs_review", i))
	}
	result := pickerResult(entries)
	result.Active = []review.Attempt{{ID: "attempt-1", Stack: entries[0].Stack, Status: "reviewing"}}

	model := newModel(result)
	before := ansi.Strip(model.View().Content)
	assert.Contains(t, before, "Timber review: feature (main)")
	assert.Contains(t, before, "Feature A")
	assert.Contains(t, before, "Needs review")
	assert.Contains(t, before, "Active attempt: attempt-1")
	assert.Contains(t, before, "enter review")
	assert.Contains(t, before, "› Needs review")

	sized, _ := model.Update(tea.WindowSizeMsg{Width: 80, Height: 8})
	ended := pressKeys(t, sized, tea.KeyPressMsg{Code: tea.KeyEnd})
	after := ansi.Strip(ended.View().Content)
	assert.Contains(t, after, "Feature F")
	assert.NotContains(t, after, "Feature A\n")
}

func TestModelViewExplainsEmptyStacks(t *testing.T) {
	t.Parallel()
	model := newModel(pickerResult(nil))

	view := ansi.Strip(model.View().Content)
	assert.Contains(t, view, "No stacks to review.")

	_, command := model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	assert.Nil(t, command, "enter with no stacks must not launch a review")
}
