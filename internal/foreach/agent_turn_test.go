package foreach

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyAgentTurn(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)
	after := base.Add(time.Second)

	cases := []struct {
		name       string
		initial    job
		state      agentTurnState
		wantDone   bool
		wantExited bool
		wantState  string
		wantErr    string
		wantActive bool
	}{
		{
			name:     "working stays active",
			initial:  job{agent: true},
			state:    agentTurnState{reported: programStatus{State: "working", Updated: after}},
			wantDone: false,
		},
		{
			name:     "idle finishes turn while process stays live",
			initial:  job{agent: true},
			state:    agentTurnState{reported: programStatus{State: "idle", Updated: after}},
			wantDone: true,
		},
		{
			name:      "blocked releases slot and records blocked state",
			initial:   job{agent: true},
			state:     agentTurnState{reported: programStatus{State: "blocked", Updated: after}},
			wantDone:  true,
			wantState: "blocked",
		},
		{
			name:     "error finishes turn with reported message",
			initial:  job{agent: true},
			state:    agentTurnState{reported: programStatus{State: "error", Message: "rate limited", Updated: after}},
			wantDone: true,
			wantErr:  "rate limited",
		},
		{
			name:     "follow-up ignores stale pre-prompt idle record",
			initial:  job{agent: true, followUp: true, agentAt: base},
			state:    agentTurnState{reported: programStatus{State: "idle", Updated: base}},
			wantDone: false,
		},
		{
			name:     "follow-up finishes on newer idle record",
			initial:  job{agent: true, followUp: true, agentAt: base},
			state:    agentTurnState{reported: programStatus{State: "idle", Updated: after}},
			wantDone: true,
		},
		{
			name:       "lifecycle done marks process exited",
			initial:    job{agent: true},
			state:      agentTurnState{lifecycle: programStatus{State: "done", Updated: after}},
			wantDone:   true,
			wantExited: true,
		},
		{
			name:       "lifecycle error marks process exited with message",
			initial:    job{agent: true},
			state:      agentTurnState{lifecycle: programStatus{State: "error", Message: "exit status 1", Updated: after}},
			wantDone:   true,
			wantExited: true,
			wantErr:    "exit status 1",
		},
		{
			name:     "herdr follow-up waits for working before accepting idle",
			initial:  job{agent: true, followUp: true},
			state:    agentTurnState{herdr: "idle"},
			wantDone: false,
		},
		{
			name:       "herdr follow-up records working transition",
			initial:    job{agent: true, followUp: true},
			state:      agentTurnState{herdr: "working"},
			wantDone:   false,
			wantActive: true,
		},
		{
			name:       "herdr follow-up finishes once active then blocked",
			initial:    job{agent: true, followUp: true, sawActive: true},
			state:      agentTurnState{herdr: "blocked"},
			wantDone:   true,
			wantState:  "blocked",
			wantActive: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			item := tc.initial
			got := applyAgentTurn(&item, tc.state)
			assert.Equal(t, tc.wantDone, got)
			assert.Equal(t, tc.wantDone, item.done)
			assert.Equal(t, tc.wantExited, item.exited)
			assert.Equal(t, tc.wantState, item.state)
			assert.Equal(t, tc.wantActive, item.sawActive)
			if tc.wantErr != "" {
				require.ErrorContains(t, item.err, tc.wantErr)
			} else {
				require.NoError(t, item.err)
			}
		})
	}
}
