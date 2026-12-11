package picker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber/review"
)

func TestRunReviewsSelectedStackThenReloadsUntilQuit(t *testing.T) {
	t.Parallel()
	entries := []review.Entry{
		stackEntry("First feature", "needs_review", 0),
		stackEntry("Second feature", "needs_review", 1),
	}
	result := review.Result{View: review.Snapshot{Branch: "feature"}, Entries: entries}
	steps := []struct {
		entry  review.Entry
		action Action
	}{
		{entry: entries[1], action: ActionReview},
		{action: ActionRefresh},
		{action: ActionQuit},
	}
	statusCalls := 0
	pickCalls := 0
	var reviewed []string
	var output bytes.Buffer
	command := &Command{
		Output:      &output,
		Interactive: func(io.Reader) bool { return true },
		Status: func(context.Context) (review.Result, error) {
			statusCalls++
			return result, nil
		},
		Pick: func(context.Context, io.Reader, io.Writer, review.Result) (review.Entry, Action, error) {
			step := steps[pickCalls]
			pickCalls++
			return step.entry, step.action, nil
		},
		Review: func(_ context.Context, tip string) (review.Result, error) {
			reviewed = append(reviewed, tip)
			return review.Result{
				Command: "commits",
				Status:  "approved",
				Entries: []review.Entry{{Stack: entries[1].Stack, Status: "approved"}},
			}, nil
		},
	}

	err := command.Run(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []string{entries[1].Stack.Tip}, reviewed)
	assert.Equal(t, 3, statusCalls, "status reloads after review and after refresh")
	assert.Equal(t, 3, pickCalls)
	assert.Contains(t, output.String(), "Second feature")
	assert.Contains(t, output.String(), "Approved. Approval applies only to the recorded commits.")
}

func TestRunNeedsTerminalBeforeLoadingStatus(t *testing.T) {
	t.Parallel()
	statusCalls := 0
	command := &Command{
		Interactive: func(io.Reader) bool { return false },
		Status: func(context.Context) (review.Result, error) {
			statusCalls++
			return review.Result{}, nil
		},
		Pick: func(context.Context, io.Reader, io.Writer, review.Result) (review.Entry, Action, error) {
			assert.Fail(t, "picker must not run without a terminal")
			return review.Entry{}, ActionQuit, nil
		},
	}

	err := command.Run(t.Context())

	require.ErrorContains(t, err, "needs a terminal")
	assert.Zero(t, statusCalls)
}

func TestRunPropagatesStatusAndReviewErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		status StatusFunc
		review ReviewFunc
		pick   PickFunc
	}{
		{
			name: "status",
			status: func(context.Context) (review.Result, error) {
				return review.Result{}, errors.New("no upstream")
			},
			pick: func(context.Context, io.Reader, io.Writer, review.Result) (review.Entry, Action, error) {
				assert.Fail(t, "picker must not run when status fails")
				return review.Entry{}, ActionQuit, nil
			},
		},
		{
			name: "review",
			status: func(context.Context) (review.Result, error) {
				return review.Result{Entries: []review.Entry{stackEntry("Feature", "needs_review", 0)}}, nil
			},
			pick: func(_ context.Context, _ io.Reader, _ io.Writer, result review.Result) (review.Entry, Action, error) {
				return result.Entries[0], ActionReview, nil
			},
			review: func(context.Context, string) (review.Result, error) {
				return review.Result{}, errors.New("tuicr failed")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			command := &Command{
				Output:      io.Discard,
				Interactive: func(io.Reader) bool { return true },
				Status:      test.status,
				Pick:        test.pick,
				Review:      test.review,
			}

			err := command.Run(t.Context())

			require.Error(t, err)
		})
	}
}
