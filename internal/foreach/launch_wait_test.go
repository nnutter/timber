package foreach

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNextWaitDelayBacksOffAndCaps(t *testing.T) {
	t.Parallel()

	delay := nextWaitDelay(0, 500*time.Millisecond)
	assert.Equal(t, localWaitInterval, delay)

	got := []time.Duration{delay}
	for range 5 {
		delay = nextWaitDelay(delay, 500*time.Millisecond)
		got = append(got, delay)
	}
	assert.Equal(t, []time.Duration{
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		500 * time.Millisecond,
		500 * time.Millisecond,
	}, got)
}

func TestWaitForCommandTabAvoidsEarlyProcessCalls(t *testing.T) {
	t.Parallel()

	block := "test-wait-tab-" + rand.Text()
	socketPath := commandTabSocket(block)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(socketPath)) })

	var calls atomic.Int32
	run := batchRun{
		session: "session:1",
		command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			calls.Add(1)
			return exec.CommandContext(ctx, "printf", "%s", `{}`)
		},
	}

	go func() {
		time.Sleep(80 * time.Millisecond)
		if os.MkdirAll(filepath.Dir(socketPath), 0o700) == nil {
			_ = os.WriteFile(socketPath, nil, 0o600)
		}
	}()

	require.NoError(t, waitForCommandTab(t.Context(), run, block))
	assert.Equal(t, int32(0), calls.Load(), "fast socket startup should not spawn rex block call process")
}

func TestWaitForCommandTabDetectsExitedWorker(t *testing.T) {
	t.Parallel()

	block := "test-wait-exited-" + rand.Text()
	var calls atomic.Int32
	run := batchRun{
		session: "session:1",
		command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			calls.Add(1)
			return exec.CommandContext(ctx, "printf", "%s", `{"last_exit":{"exit_code":1}}`)
		},
	}

	require.NoError(t, waitForCommandTab(t.Context(), run, block))
	assert.Equal(t, int32(1), calls.Load())
}

func TestWaitForWorkerBacksOffPolling(t *testing.T) {
	t.Parallel()

	var statusCalls atomic.Int32
	run := batchRun{
		session: "session:1",
		command: func(ctx context.Context, _ string, args ...string) *exec.Cmd {
			if len(args) > 0 {
				if args[len(args)-1] == "program_status" {
					if statusCalls.Add(1) >= 3 {
						return exec.CommandContext(ctx, "printf", "%s", `{"records":[{"id":"timber-agent-1","state":"working"}]}`)
					}
					return exec.CommandContext(ctx, "printf", "%s", `{"records":[]}`)
				}
			}
			return exec.CommandContext(ctx, "printf", "%s", `{"child":{"pid":42}}`)
		},
	}

	start := time.Now()
	require.NoError(t, waitForWorker(t.Context(), run, "blk-1", "timber-agent-1"))
	elapsed := time.Since(start)
	assert.Equal(t, int32(3), statusCalls.Load())
	// Two waits with backoff (50ms + 100ms) take at least ~150ms, exceeding 2x50ms.
	assert.GreaterOrEqual(t, elapsed, 130*time.Millisecond)
}
