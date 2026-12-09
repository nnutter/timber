package foreach

import (
	"context"
	"encoding/json/v2"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber"
)

func TestFetchRexSnapshotBatchesSessionRead(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	member := timber.WorktreeRef{Repo: "alpha", Path: t.TempDir()}
	agentID := agentStatusID("codex", member.Path)
	payload, err := json.Marshal(rawRexSnapshot{
		Revision: 7,
		Windows: []rawRexViewWindow{{
			Label: "alpha",
			Blocks: []rawRexViewBlock{
				{ID: "blk-agent", Label: agentPaneLabel, Creator: "com.superlogical.terminal"},
				{ID: "blk-cmd", Label: commandPaneLabel, Creator: "com.superlogical.terminal"},
				{ID: "blk-other", Label: "notes", Creator: "com.superlogical.notes"},
			},
		}},
		Blocks: map[string]rawRexBlockSnapshot{
			"blk-agent": {
				Process: new(terminalProcess{Child: new(terminalProcessInfo{PID: 42, Name: "codex"})}),
				Status: new(rawRexProgramStatus{Records: []programStatus{
					{ID: agentID, State: "working", App: "timber", Updated: now},
					{ID: "turn", State: "blocked", App: "codex", Updated: now.Add(time.Second)},
				}}),
			},
			"blk-cmd": {
				Process: new(terminalProcess{LastExit: new(terminalExit{Code: 0})}),
				Status: new(rawRexProgramStatus{Records: []programStatus{
					{ID: "timber", State: "done", App: "timber", Updated: now},
				}}),
			},
		},
	})
	require.NoError(t, err)

	var calls atomic.Int32
	var gotArgs []string
	run := batchRun{
		session: "session:1",
		command: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			calls.Add(1)
			gotArgs = append([]string{name}, args...)
			return exec.CommandContext(ctx, "printf", "%s", string(payload))
		},
	}

	snapshot, err := fetchRexSnapshot(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load(), "batched snapshot should spawn exactly one rex subprocess")
	require.GreaterOrEqual(t, len(gotArgs), 4)
	assert.Equal(t, []string{"rex", "do", "-s", "session:1"}, gotArgs[:4])
	assert.Equal(t, 7, snapshot.revision)

	panes, err := snapshot.worktreePanes(t.Context())
	require.NoError(t, err)
	assert.Equal(t, worktreePanes{agent: "blk-agent", command: "blk-cmd", anchor: "blk-agent"}, panes["alpha"])

	active, err := snapshot.activeAgents()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{agentID: "blk-agent"}, active)

	rows, err := observeWorktrees(t.Context(), snapshot, []timber.WorktreeRef{member}, nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "blocked", rows[0].agent.state)
	assert.Equal(t, "codex", rows[0].agent.agent)
	assert.Equal(t, "done", rows[0].command.state)
}

func TestRexSnapshotErrorsAndDuplicates(t *testing.T) {
	t.Parallel()

	t.Run("duplicate live agents fail", func(t *testing.T) {
		t.Parallel()
		running := new(terminalProcess{Child: new(terminalProcessInfo{PID: 10})})
		status := new(rawRexProgramStatus{Records: []programStatus{{ID: "timber-agent-dup", State: "working"}}})
		snapshot := buildRexSnapshot("session:1", rawRexSnapshot{
			Blocks: map[string]rawRexBlockSnapshot{
				"blk-a": {Process: running, Status: status},
				"blk-b": {Process: running, Status: status},
			},
		})
		_, err := snapshot.activeAgents()
		require.ErrorContains(t, err, "multiple live agents")
	})

	t.Run("exited agent is ignored", func(t *testing.T) {
		t.Parallel()
		exited := new(terminalProcess{LastExit: new(terminalExit{Code: 1})})
		status := new(rawRexProgramStatus{Records: []programStatus{{ID: "timber-agent-old", State: "working"}}})
		snapshot := buildRexSnapshot("session:1", rawRexSnapshot{
			Blocks: map[string]rawRexBlockSnapshot{
				"blk-a": {Process: exited, Status: status},
			},
		})
		active, err := snapshot.activeAgents()
		require.NoError(t, err)
		assert.Empty(t, active)
	})

	t.Run("missing block and per-block errors surface", func(t *testing.T) {
		t.Parallel()
		snapshot := buildRexSnapshot("session:1", rawRexSnapshot{
			Blocks: map[string]rawRexBlockSnapshot{
				"blk-err": {ProcessErr: "boom-proc", StatusErr: "boom-status"},
			},
		})
		var proc terminalProcess
		require.ErrorContains(t, snapshot.process(t.Context(), "missing", &proc), "not found")
		require.ErrorContains(t, snapshot.process(t.Context(), "blk-err", &proc), "boom-proc")
		_, err := snapshot.statuses(t.Context(), "blk-err")
		require.ErrorContains(t, err, "boom-status")
	})
}
