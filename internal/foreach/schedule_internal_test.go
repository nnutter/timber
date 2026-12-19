package foreach

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber"
)

func TestSplitWave(t *testing.T) {
	t.Parallel()
	members := []timber.WorktreeRef{
		{Repo: "a", Path: "/a"},
		{Repo: "b", Path: "/b"},
		{Repo: "c", Path: "/c"},
		{Repo: "d", Path: "/d"},
	}
	cmdTask := Task{Shell: "true"}
	agentTask := Task{Agent: "codex", Prompt: "hi"}

	cases := []struct {
		name       string
		task       Task
		jobs       []job
		limit      int
		wantReady  []string
		wantQueued []string
	}{
		{
			name:       "unlimited dispatches all",
			task:       cmdTask,
			limit:      0,
			wantReady:  []string{"a", "b", "c", "d"},
			wantQueued: nil,
		},
		{
			name:       "limit splits ready and queued",
			task:       cmdTask,
			limit:      2,
			wantReady:  []string{"a", "b"},
			wantQueued: []string{"c", "d"},
		},
		{
			name:       "active jobs in same lane reduce available slots",
			task:       cmdTask,
			jobs:       []job{{repo: "x", done: false}, {repo: "y", done: true}},
			limit:      2,
			wantReady:  []string{"a"},
			wantQueued: []string{"b", "c", "d"},
		},
		{
			name:       "active commands do not reduce agent slots",
			task:       agentTask,
			jobs:       []job{{repo: "x", agent: false, done: false}, {repo: "y", agent: false, done: false}},
			limit:      2,
			wantReady:  []string{"a", "b"},
			wantQueued: []string{"c", "d"},
		},
		{
			name:       "full lane queues everything",
			task:       agentTask,
			jobs:       []job{{repo: "x", agent: true, done: false}, {repo: "y", agent: true, done: false}},
			limit:      2,
			wantReady:  nil,
			wantQueued: []string{"a", "b", "c", "d"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ready, queued := splitWave(members, tc.task, tc.jobs, tc.limit)
			var gotReady, gotQueued []string
			for _, member := range ready {
				gotReady = append(gotReady, member.Repo)
			}
			for _, item := range queued {
				gotQueued = append(gotQueued, item.member.Repo)
			}
			assert.Equal(t, tc.wantReady, gotReady)
			assert.Equal(t, tc.wantQueued, gotQueued)
		})
	}
}

func TestPopQueuedWave(t *testing.T) {
	t.Parallel()
	cmdA := Task{Shell: "echo a"}
	cmdB := Task{Shell: "echo b"}
	agentTask := Task{Agent: "codex", Prompt: "check"}

	queue := []queuedItem{
		{member: timber.WorktreeRef{Repo: "r1"}, task: cmdA},
		{member: timber.WorktreeRef{Repo: "r2"}, task: cmdA},
		{member: timber.WorktreeRef{Repo: "r3"}, task: cmdB},
		{member: timber.WorktreeRef{Repo: "r4"}, task: agentTask},
	}

	// Command lane is full, agent lane has 1 slot: pops the agent item.
	activeCmds := []job{{repo: "a", done: false}, {repo: "b", done: false}}
	members, task, remaining := popQueuedWave(queue, activeCmds, 2)
	require.Len(t, members, 1)
	assert.Equal(t, "r4", members[0].Repo)
	assert.Equal(t, agentTask, task)
	require.Len(t, remaining, 3)

	// Command lane opens 3 slots: pops only the matching cmdA prefix (r1, r2), leaving cmdB (r3).
	members, task, remaining = popQueuedWave(remaining, nil, 3)
	require.Len(t, members, 2)
	assert.Equal(t, []string{"r1", "r2"}, []string{members[0].Repo, members[1].Repo})
	assert.Equal(t, cmdA, task)
	require.Len(t, remaining, 1)
	assert.Equal(t, "r3", remaining[0].member.Repo)
}
