package foreach

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber"
)

type countingObserver struct {
	processCalls  atomic.Int32
	statusCalls   atomic.Int32
	agentCalls    atomic.Int32
	panesCalls    atomic.Int32
	panes         map[string]worktreePanes
	processes     map[string]terminalProcess
	statusRecords map[string][]programStatus
	herdrStates   map[string]string
}

func (o *countingObserver) agentState(_ context.Context, block string) (string, bool) {
	o.agentCalls.Add(1)
	state, ok := o.herdrStates[block]
	return state, ok
}

func (o *countingObserver) process(_ context.Context, block string, out *terminalProcess) error {
	o.processCalls.Add(1)
	*out = o.processes[block]
	return nil
}

func (o *countingObserver) statuses(_ context.Context, block string) ([]programStatus, error) {
	o.statusCalls.Add(1)
	return o.statusRecords[block], nil
}

func (o *countingObserver) worktreePanes(_ context.Context) (map[string]worktreePanes, error) {
	o.panesCalls.Add(1)
	return o.panes, nil
}

func TestCachedObserverDeduplicatesRefreshAndDashboard(t *testing.T) {
	t.Parallel()

	member := timber.WorktreeRef{Repo: "alpha", Path: t.TempDir()}
	statusID := agentStatusID("codex", member.Path)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	base := new(countingObserver{
		panes: map[string]worktreePanes{
			"alpha": {agent: "blk-agent", command: "blk-cmd"},
		},
		processes: map[string]terminalProcess{
			"blk-agent": {Child: new(terminalProcessInfo{PID: 100, Name: "codex"})},
		},
		statusRecords: map[string][]programStatus{
			"blk-agent": {
				{ID: statusID, State: "working", App: "timber", Updated: now},
				{ID: "agent", State: "idle", App: "codex", Updated: now.Add(time.Second)},
			},
			"blk-cmd": {
				{ID: "timber", State: "done", App: "timber", Updated: now},
			},
		},
	})
	observer := newCachedObserver(base)

	jobs := refreshJobs(t.Context(), observer, []job{
		{repo: "alpha", agent: true, block: "blk-agent", statusID: statusID},
	})
	rows, err := observeWorktrees(t.Context(), observer, []timber.WorktreeRef{member}, nil)
	require.NoError(t, err)

	require.Len(t, jobs, 1)
	assert.True(t, jobs[0].done)
	require.Len(t, rows, 1)
	assert.Equal(t, "idle", rows[0].agent.state)
	assert.Equal(t, "codex", rows[0].agent.agent)
	assert.Equal(t, "done", rows[0].command.state)

	assert.Equal(t, int32(1), base.processCalls.Load(), "agent block process should be queried once across job and dashboard observation")
	assert.Equal(t, int32(2), base.statusCalls.Load(), "each distinct block should have statuses queried once")
	assert.Equal(t, int32(1), base.agentCalls.Load(), "agentState should be queried once per block")
	assert.Equal(t, int32(1), base.panesCalls.Load(), "worktreePanes should be queried once")
}

func TestRefreshJobsChecksLocalResultBeforeProcess(t *testing.T) {
	t.Parallel()

	resultPath := filepath.Join(t.TempDir(), "result")
	require.NoError(t, os.WriteFile(resultPath, nil, 0o600))

	base := new(countingObserver{})
	jobs := refreshJobs(t.Context(), base, []job{
		{repo: "alpha", block: "blk-cmd", result: resultPath},
	})

	require.Len(t, jobs, 1)
	assert.True(t, jobs[0].done)
	require.NoError(t, jobs[0].err)
	assert.Equal(t, int32(0), base.processCalls.Load(), "completed local result file should skip orchestrator process query")
}
