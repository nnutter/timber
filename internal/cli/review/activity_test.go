package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/testenv"
	"github.com/nnutter/timber/internal/timber/review"
)

func TestReviewRunningReportsLiveLockNotPersistedAttempt(t *testing.T) {
	dir := featureRepo(t)
	path, err := review.WorktreePath(t.Context(), dir)
	require.NoError(t, err)
	check := func(cwd string, running bool) {
		t.Helper()
		out, terminal, err := execute(t, cwd, "status", "--is-reviewing", "--json")
		require.NoError(t, err)
		require.Empty(t, terminal)
		want := `{"version":1,"command":"status","is_reviewing":false}`
		if running {
			want = `{"version":1,"command":"status","is_reviewing":true}`
		}
		require.JSONEq(t, want, out)
	}
	check(dir, false)
	_, err = os.Stat(filepath.Dir(path))
	require.ErrorIs(t, err, os.ErrNotExist)
	view, err := (review.Repository{Dir: dir}).Snapshot(t.Context())
	require.NoError(t, err)
	require.NoError(t, (review.Store{Path: view.Path}).Update(func(state *review.State) error {
		state.Attempts = append(state.Attempts, review.Attempt{ID: "interrupted", Stack: view.Stacks[0], Status: "reviewing", StartedAt: "2026-01-01T00:00:00Z"})
		return nil
	}))
	check(dir, false)
	other := filepath.Join(t.TempDir(), "checkout")
	git(t, dir, "worktree", "add", "-b", "other", other, "HEAD")
	pause := func(cwd string) {
		t.Helper()
		cmd := testenv.GitCommand(t, cwd, "rebase", "--force-rebase", "--exec", "false", "HEAD~1")
		output, err := cmd.CombinedOutput()
		require.Error(t, err, string(output))
		require.Empty(t, git(t, cwd, "branch", "--show-current"))
	}
	// A live review holds the lock for the whole of tuicr, so a paused replay
	// must still identify its branch, including in a linked worktree, without
	// treating another branch's lock as its own.
	started := filepath.Join(t.TempDir(), "started")
	released := filepath.Join(t.TempDir(), "released")
	t.Setenv("TEST_STARTED", started)
	t.Setenv("TEST_RELEASED", released)
	installFakeTuicr(t, `printf started > "$TEST_STARTED"
while [ ! -f "$TEST_RELEASED" ]; do sleep 0.05; done`)
	reviewer := review.Reviewer{Service: review.Service{Repository: review.Repository{Dir: dir}}}
	finished := make(chan struct{})
	var reviewErr error
	go func() {
		defer close(finished)
		_, reviewErr = reviewer.Review(t.Context(), review.ReviewOptions{})
	}()
	t.Cleanup(func() { <-finished })
	require.Eventually(t, func() bool {
		select {
		case <-finished:
			return true
		default:
		}
		_, err := os.Stat(started)
		return err == nil
	}, 30*time.Second, 10*time.Millisecond, "tuicr did not start")
	select {
	case <-finished:
		require.FailNowf(t, "review exited before the test released tuicr", "review error: %v", reviewErr)
	default:
	}
	check(dir, true)
	check(other, false)
	pause(dir)
	pause(other)
	check(dir, true)
	check(other, false)
	for _, cwd := range []string{dir, other} {
		git(t, cwd, "rebase", "--abort")
	}
	require.NoError(t, os.WriteFile(released, nil, 0o600))
	<-finished
	require.NoError(t, reviewErr)
	check(dir, false)
	check(other, false)
	// A detached checkout without rebase metadata has no branch to check.
	git(t, dir, "checkout", "--detach")
	out, terminal, err := execute(t, dir, "status", "--is-reviewing", "--json")
	require.Error(t, err)
	require.Empty(t, terminal)
	require.Contains(t, out, `"status":"error"`)
}

func TestReviewRunningOutsideRepository(t *testing.T) {
	t.Parallel()
	out, terminal, err := execute(t, t.TempDir(), "status", "--is-reviewing", "--json")
	require.Error(t, err)
	require.Empty(t, terminal)
	require.Contains(t, out, `"status":"error"`)
}

func TestStatusIsReviewingTerminalAndConflicts(t *testing.T) {
	t.Parallel()
	dir := featureRepo(t)
	out, terminal, err := execute(t, dir, "status", "--is-reviewing")
	require.NoError(t, err)
	require.Empty(t, terminal)
	require.Contains(t, out, "Is reviewing: false")
	out, terminal, err = execute(t, dir, "status", "--is-reviewing", "--json")
	require.NoError(t, err)
	require.Empty(t, terminal)
	require.Contains(t, out, `"is_reviewing"`)
	for _, args := range [][]string{
		{"status", "--is-reviewing", "--needs-review", "--json"},
		{"status", "--is-reviewing", "--verbose", "--json"},
	} {
		out, terminal, err := execute(t, dir, args...)
		require.Error(t, err)
		require.Empty(t, terminal)
		require.Contains(t, out, `"status":"error"`)
	}
}
