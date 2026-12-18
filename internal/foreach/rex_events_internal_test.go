package foreach

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyRexEvent(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	newState := func() *rexSnapshot {
		return buildRexSnapshot("session:1", rawRexSnapshot{
			Revision: 3,
			Blocks: map[string]rawRexBlockSnapshot{
				"blk-1": {
					Process: new(terminalProcess{Child: new(terminalProcessInfo{PID: 100, Name: "codex"})}),
					Status: new(rawRexProgramStatus{Records: []programStatus{
						{ID: "timber", State: "working", App: "timber", Updated: base},
					}}),
				},
			},
		})
	}

	mustEvent := func(t *testing.T, raw string) rexEventEnvelope {
		t.Helper()
		var ev rexEventEnvelope
		require.NoError(t, json.Unmarshal([]byte(raw), &ev))
		return ev
	}

	t.Run("program status changed updates newer record and ignores stale", func(t *testing.T) {
		t.Parallel()
		state := newState()
		stale := mustEvent(t, fmt.Sprintf(`{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"blk-1","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"timber","record":{"id":"timber","state":"done","updated_at":%q}}}}}}`, base.Add(-time.Second).Format(time.RFC3339Nano)))
		assert.Equal(t, eventNoChange, applyRexEvent(state, stale))
		assert.Equal(t, "working", state.blocks["blk-1"].statuses["timber"].State)

		fresh := mustEvent(t, fmt.Sprintf(`{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"blk-1","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"timber","record":{"id":"timber","state":"done","msg":"ok","updated_at":%q}}}}}}`, base.Add(time.Second).Format(time.RFC3339Nano)))
		assert.Equal(t, eventChanged, applyRexEvent(state, fresh))
		assert.Equal(t, "done", state.blocks["blk-1"].statuses["timber"].State)
		assert.Equal(t, "ok", state.blocks["blk-1"].statuses["timber"].Message)
	})

	t.Run("program status removed deletes listed IDs", func(t *testing.T) {
		t.Parallel()
		state := newState()
		ev := mustEvent(t, `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"blk-1","creator_name":"com.superlogical.terminal","name":"program_status_removed","payload":{"ids":["timber"]}}}}}`)
		assert.Equal(t, eventChanged, applyRexEvent(state, ev))
		assert.Empty(t, state.blocks["blk-1"].statuses)
		assert.Equal(t, eventNoChange, applyRexEvent(state, ev))
	})

	t.Run("child exited marks process exited", func(t *testing.T) {
		t.Parallel()
		state := newState()
		ev := mustEvent(t, `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"blk-1","creator_name":"com.superlogical.terminal","name":"child_exited","payload":{"exit_code":7,"error":"exit status 7"}}}}}`)
		assert.Equal(t, eventChanged, applyRexEvent(state, ev))
		assert.False(t, state.blocks["blk-1"].process.running())
		require.NotNil(t, state.blocks["blk-1"].process.LastExit)
		assert.Equal(t, 7, state.blocks["blk-1"].process.LastExit.Code)
		assert.Equal(t, "exit status 7", state.blocks["blk-1"].process.LastExit.Error)
	})

	t.Run("session view changed respects revision", func(t *testing.T) {
		t.Parallel()
		state := newState()
		older := mustEvent(t, `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"session_view_changed","payload":{"revision":3}}}}`)
		assert.Equal(t, eventNoChange, applyRexEvent(state, older))

		newer := mustEvent(t, `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"session_view_changed","payload":{"revision":4}}}}`)
		assert.Equal(t, eventNeedResync, applyRexEvent(state, newer))
	})

	t.Run("unknown block event requests resync", func(t *testing.T) {
		t.Parallel()
		state := newState()
		ev := mustEvent(t, `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"blk-new","creator_name":"com.superlogical.terminal","name":"child_exited","payload":{"exit_code":0}}}}}`)
		assert.Equal(t, eventNeedResync, applyRexEvent(state, ev))
	})

	t.Run("block closed removes block and session destroyed matches session", func(t *testing.T) {
		t.Parallel()
		state := newState()
		closed := mustEvent(t, `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_closed","payload":{"block_id":"blk-1"}}}}`)
		assert.Equal(t, eventChanged, applyRexEvent(state, closed))
		assert.Empty(t, state.blocks)

		otherSession := mustEvent(t, `{"type":"session_destroyed","payload":{"session_id":"session:other"}}`)
		assert.Equal(t, eventNoChange, applyRexEvent(state, otherSession))

		thisSession := mustEvent(t, `{"type":"session_destroyed","payload":{"session_id":"session:1"}}`)
		assert.Equal(t, eventSessionDestroyed, applyRexEvent(state, thisSession))
	})
}

func TestRexWatcherStreamsEventsAndReconnects(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	snapshotJSON, err := json.Marshal(rawRexSnapshot{
		Revision: 1,
		Windows: []rawRexViewWindow{{
			Label: "alpha",
			Blocks: []rawRexViewBlock{
				{ID: "blk-1", Label: commandPaneLabel, Creator: "com.superlogical.terminal"},
			},
		}},
		Blocks: map[string]rawRexBlockSnapshot{
			"blk-1": {
				Process: new(terminalProcess{Child: new(terminalProcessInfo{PID: 50, Name: "sh"})}),
				Status: new(rawRexProgramStatus{Records: []programStatus{
					{ID: "timber", State: "working", App: "timber", Updated: now},
				}}),
			},
		},
	})
	require.NoError(t, err)

	dir := t.TempDir()
	eventFile := filepath.Join(dir, "events.jsonl")
	doneEvent := fmt.Sprintf(`{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"blk-1","creator_name":"com.superlogical.terminal","name":"program_status_changed","payload":{"id":"timber","record":{"id":"timber","state":"done","app":"timber","updated_at":%q}}}}}}`, now.Add(time.Second).Format(time.RFC3339Nano))
	require.NoError(t, os.WriteFile(eventFile, []byte(doneEvent+"\n"), 0o600))

	var doCalls atomic.Int32
	var eventStreams atomic.Int32
	run := batchRun{
		session: "session:1",
		command: func(ctx context.Context, _ string, args ...string) *exec.Cmd {
			if len(args) > 0 {
				if args[0] == "events" {
					if eventStreams.Add(1) == 1 {
						// First stream emits one event then disconnects to exercise reconnect.
						return exec.CommandContext(ctx, "sh", "-c", `sleep 0.05; cat "$1"; sleep 0.1`, "sh", eventFile)
					}
					return exec.CommandContext(ctx, "sh", "-c", `while :; do sleep 1; done`)
				}
			}
			doCalls.Add(1)
			return exec.CommandContext(ctx, "printf", "%s", string(snapshotJSON))
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	watcher := startRexWatcher(ctx, run, batchLabel("wave"))
	t.Cleanup(func() {
		cancel()
		watcher.wait()
	})

	select {
	case <-watcher.updates():
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for initial watcher notification")
	}

	require.Eventually(t, func() bool {
		update := watcher.current()
		if update.snapshot == nil {
			return false
		}
		records, err := update.snapshot.statuses(t.Context(), "blk-1")
		if err != nil {
			return false
		}
		if len(records) != 1 {
			return false
		}
		return records[0].State == "done"
	}, 5*time.Second, 10*time.Millisecond, "watcher should apply streamed program_status_changed without extra polling")

	require.Eventually(t, func() bool {
		if eventStreams.Load() < 2 {
			return false
		}
		return doCalls.Load() >= 2
	}, 5*time.Second, 10*time.Millisecond, "watcher should reconnect and re-hydrate after stream EOF")
}

func TestRexWatcherSetSessionTransitionsFromIdle(t *testing.T) {
	t.Parallel()

	snapshotJSON, err := json.Marshal(rawRexSnapshot{
		Revision: 2,
		Windows: []rawRexViewWindow{{
			Label: "alpha",
			Blocks: []rawRexViewBlock{
				{ID: "blk-1", Label: commandPaneLabel, Creator: "com.superlogical.terminal"},
			},
		}},
		Blocks: map[string]rawRexBlockSnapshot{
			"blk-1": {
				Process: new(terminalProcess{Child: new(terminalProcessInfo{PID: 50, Name: "sh"})}),
			},
		},
	})
	require.NoError(t, err)

	run := batchRun{
		command: func(ctx context.Context, _ string, args ...string) *exec.Cmd {
			if len(args) > 0 {
				switch args[0] {
				case "events":
					return exec.CommandContext(ctx, "sh", "-c", `while :; do sleep 1; done`)
				case "session":
					return exec.CommandContext(ctx, "printf", "%s", `{"sessions":[]}`)
				}
			}
			return exec.CommandContext(ctx, "printf", "%s", string(snapshotJSON))
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	watcher := startRexWatcher(ctx, run, batchLabel("wave"))
	t.Cleanup(func() {
		cancel()
		watcher.wait()
	})

	require.Eventually(t, func() bool {
		return watcher.current().snapshot != nil
	}, 5*time.Second, 10*time.Millisecond)

	seq := watcher.syncSession("session:new")

	require.Eventually(t, func() bool {
		update := watcher.current()
		if update.session != "session:new" {
			return false
		}
		if update.syncSeq < seq {
			return false
		}
		if update.snapshot == nil {
			return false
		}
		_, ok := update.snapshot.blocks["blk-1"]
		return ok
	}, 5*time.Second, 10*time.Millisecond, "syncSession should switch watcher from server events to the new session and advance syncSeq")
}
