package foreach

import (
	"bufio"
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShellPromptReadyWaitsPastOnePoll(t *testing.T) {
	t.Parallel()
	requestRead, requestWrite, replyRead, replyWrite := promptPipes(t)
	prompt := &shellPrompt{request: requestWrite, reply: replyRead, active: true}
	result := make(chan bool, 1)
	go func() { result <- prompt.ready(t.Context()) }()

	line, err := bufio.NewReader(requestRead).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "q\n", line)
	time.Sleep(3 * promptReadyPoll)
	_, err = replyWrite.WriteString("y")
	require.NoError(t, err)
	assert.True(t, <-result)
	assert.True(t, prompt.active)
}

func TestShellPromptReadyStopsWhenContextEnds(t *testing.T) {
	t.Parallel()
	requestRead, requestWrite, replyRead, _ := promptPipes(t)
	prompt := &shellPrompt{request: requestWrite, reply: replyRead, active: true}
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan bool, 1)
	go func() { result <- prompt.ready(ctx) }()

	line, err := bufio.NewReader(requestRead).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "q\n", line)
	cancel()
	assert.False(t, <-result)
}

func promptPipes(t *testing.T) (*os.File, *os.File, *os.File, *os.File) {
	t.Helper()
	requestRead, requestWrite, err := os.Pipe()
	require.NoError(t, err)
	replyRead, replyWrite, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = requestRead.Close()
		_ = requestWrite.Close()
		_ = replyRead.Close()
		_ = replyWrite.Close()
	})
	return requestRead, requestWrite, replyRead, replyWrite
}
