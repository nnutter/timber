package foreach

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunTabTerminatesChildOnHangup(t *testing.T) {
	if os.Getenv("TIMBER_TEST_RUNTAB_HANGUP") == "1" {
		runTabHangupHelper(t)
		return
	}

	t.Parallel()
	workDir := t.TempDir()
	// Unix sockets have a short path limit on macOS and Linux.
	socketRoot, err := os.MkdirTemp("/tmp", "timber-tab-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(socketRoot) })

	block := "test-hangup-" + filepath.Base(socketRoot)
	signalSocket := filepath.Join(socketRoot, "sig", "s")
	pidFile := filepath.Join(workDir, "child.pid")
	tabSocketDir := filepath.Dir(commandTabSocket(block))
	t.Cleanup(func() { _ = os.RemoveAll(tabSocketDir) })

	executable, err := os.Executable()
	require.NoError(t, err)
	helper := exec.CommandContext(t.Context(), executable, "-test.run=^TestRunTabTerminatesChildOnHangup$")
	helper.Env = append(os.Environ(),
		"TIMBER_TEST_RUNTAB_HANGUP=1",
		"TIMBER_TEST_WORK_DIR="+workDir,
		"TIMBER_TEST_SIGNAL_SOCKET="+signalSocket,
		"TIMBER_TEST_PID_FILE="+pidFile,
		"REX_BLOCK="+block,
	)

	master, err := pty.Start(helper)
	require.NoError(t, err)
	closed := false
	closeMaster := func() {
		if !closed {
			closed = true
			_ = master.Close()
		}
	}
	t.Cleanup(closeMaster)
	t.Cleanup(func() { _ = helper.Process.Kill() })

	var childPID int
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			return false
		}
		childPID = pid
		return true
	}, 5*time.Second, 25*time.Millisecond, "RunTab did not start child process")
	t.Cleanup(func() {
		if childPID > 0 {
			_ = syscall.Kill(-childPID, syscall.SIGKILL)
		}
	})

	done := make(chan error, 1)
	go func() { done <- helper.Wait() }()

	// Closing the PTY master simulates an abrupt terminal hangup.
	closeMaster()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		require.FailNow(t, "RunTab did not exit after PTY hangup")
	}

	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(childPID, 0), syscall.ESRCH)
	}, 2*time.Second, 25*time.Millisecond, "child process survived PTY hangup")
	assert.NoDirExists(t, filepath.Dir(signalSocket))
	assert.NoDirExists(t, tabSocketDir)
}

func runTabHangupHelper(t *testing.T) {
	t.Helper()
	workDir := os.Getenv("TIMBER_TEST_WORK_DIR")
	signalSocket := os.Getenv("TIMBER_TEST_SIGNAL_SOCKET")
	pidFile := os.Getenv("TIMBER_TEST_PID_FILE")
	resultPath := filepath.Join(workDir, "result")
	script := fmt.Sprintf("printf '%%d\\n' \"$$\" > %q; while :; do sleep 1; done", pidFile)
	err := RunTab(
		t.Context(),
		workDir,
		signalSocket,
		resultPath,
		"timber-agent-test",
		"",
		true,
		[]string{"/bin/sh", "-c", script},
		os.Stdin,
		os.Stdout,
		os.Stderr,
	)
	if err != nil {
		os.Exit(1)
	}
	// Exit directly so go test -cover does not fail writing its coverage
	// summary to the hung-up PTY stdout.
	os.Exit(0)
}
