package foreach

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber"
)

func TestMonitorDrainQueueInvalidatesStaleRefreshLoop(t *testing.T) {
	t.Parallel()

	member := timber.WorktreeRef{Repo: "alpha", Path: "/tmp/alpha"}
	m := new(monitor{
		ctx:     t.Context(),
		members: []timber.WorktreeRef{member},
		limit:   1,
		queue:   []queuedItem{{member: member, task: Task{Arguments: []string{"true"}}}},
		dispatch: func(_ context.Context, current batchRun, _ []timber.WorktreeRef, _ Task) (batchRun, error) {
			return current, nil
		},
	})

	initialRound := m.round
	_, cmd := m.Update(jobsMessage{round: initialRound})
	require.NotNil(t, cmd)
	require.NotNil(t, m.draining)

	<-m.draining.done
	drained := m.draining.message
	require.True(t, drained.fromQueue)

	_, refreshCmd := m.Update(drained)
	require.NotNil(t, refreshCmd)

	_, staleTickCmd := m.Update(refreshMessage{round: initialRound})
	assert.Nil(t, staleTickCmd, "stale tick from before queue drain must not start a duplicate refresh loop")

	_, staleJobsCmd := m.Update(jobsMessage{round: initialRound})
	assert.Nil(t, staleJobsCmd, "in-flight refresh from before queue drain must not schedule a duplicate tick")
}
