package foreach

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const rexSnapshotScript = `
local view, err = rex.session.view{}
if err ~= nil then error(err, 0) end
local function non_empty_list(list)
	if type(list) == "table" and #list > 0 then
		return list
	end
	return nil
end
local seen = {}
local blocks = {}
local function collect(id)
	if not id or seen[id] then return end
	seen[id] = true
	local proc, perr = rex.call("block.method", {
		session_id = rex.session_id,
		block_id = id,
		method = "process",
		args = {},
	})
	local st, serr = rex.call("block.method", {
		session_id = rex.session_id,
		block_id = id,
		method = "program_status",
		args = {},
	})
	local status = nil
	if type(st) == "table" then
		status = { records = non_empty_list(st.records) }
	end
	blocks[id] = {
		process = proc,
		process_err = perr,
		status = status,
		status_err = serr,
	}
end
local windows = {}
for _, w in ipairs(view.windows or {}) do
	local win_blocks = {}
	for _, l in ipairs(w.layers or {}) do
		for _, b in ipairs(l.blocks or {}) do
			if b.creator_name == "com.superlogical.terminal" then
				collect(b.block_id)
				win_blocks[#win_blocks + 1] = {
					block_id = b.block_id,
					label = b.label,
					creator_name = b.creator_name,
				}
			end
		end
	end
	windows[#windows + 1] = {
		label = w.label,
		blocks = non_empty_list(win_blocks),
	}
end
local listed = rex.call("session.list_blocks", { session_id = rex.session_id })
if listed and listed.blocks then
	for _, b in ipairs(listed.blocks) do
		if b.creator_name == "com.superlogical.terminal" then
			collect(b.block_id)
		end
	end
end
return {
	revision = view.revision,
	windows = non_empty_list(windows),
	blocks = blocks,
}
`

type rawRexViewBlock struct {
	ID      string `json:"block_id"`
	Label   string `json:"label"`
	Creator string `json:"creator_name"`
}

type rawRexViewWindow struct {
	Label  string            `json:"label"`
	Blocks []rawRexViewBlock `json:"blocks"`
}

type rawRexProgramStatus struct {
	Records []programStatus `json:"records"`
}

type rawRexBlockSnapshot struct {
	Process    *terminalProcess     `json:"process"`
	ProcessErr string               `json:"process_err"`
	Status     *rawRexProgramStatus `json:"status"`
	StatusErr  string               `json:"status_err"`
}

type rawRexSnapshot struct {
	Revision int                            `json:"revision"`
	Windows  []rawRexViewWindow             `json:"windows"`
	Blocks   map[string]rawRexBlockSnapshot `json:"blocks"`
}

type rexBlockState struct {
	process    terminalProcess
	processErr error
	statuses   map[string]programStatus
	statusErr  error
}

func (b *rexBlockState) activeAgentID() (string, error) {
	if b.statusErr != nil {
		return "", b.statusErr
	}
	for _, status := range b.statusSlice() {
		if !isActiveTimberAgent(status) {
			continue
		}
		if b.processErr != nil {
			return "", b.processErr
		}
		if b.process.running() {
			return status.ID, nil
		}
		break
	}
	return "", nil
}

func (b *rexBlockState) clone() *rexBlockState {
	copyState := new(rexBlockState{
		process:    b.process,
		processErr: b.processErr,
		statuses:   maps.Clone(b.statuses),
		statusErr:  b.statusErr,
	})
	if copyState.statuses == nil {
		copyState.statuses = make(map[string]programStatus)
	}
	if b.process.LastExit != nil {
		copyState.process.LastExit = new(*b.process.LastExit)
	}
	if b.process.Child != nil {
		copyState.process.Child = new(*b.process.Child)
	}
	if b.process.Foreground != nil {
		copyState.process.Foreground = new(*b.process.Foreground)
	}
	return copyState
}

func (b *rexBlockState) statusSlice() []programStatus {
	records := slices.Collect(maps.Values(b.statuses))
	slices.SortFunc(records, func(a, c programStatus) int {
		return cmp.Compare(a.ID, c.ID)
	})
	return records
}

type rexSnapshot struct {
	sessionID string
	revision  int
	panes     map[string]worktreePanes
	blocks    map[string]*rexBlockState
}

func (s *rexSnapshot) activeAgents() (map[string]string, error) {
	active := make(map[string]string)
	for _, block := range slices.Sorted(maps.Keys(s.blocks)) {
		state := s.blocks[block]
		if state == nil {
			continue
		}
		id, err := state.activeAgentID()
		if err != nil {
			return nil, err
		}
		if id == "" {
			continue
		}
		if other := active[id]; other != "" {
			return nil, fmt.Errorf("multiple live agents in terminals %s and %s", other, block)
		}
		active[id] = block
	}
	return active, nil
}

func (s *rexSnapshot) agentState(_ context.Context, _ string) (string, bool) {
	return "", false
}

func (s *rexSnapshot) clone() *rexSnapshot {
	cloned := new(rexSnapshot{
		sessionID: s.sessionID,
		revision:  s.revision,
		panes:     maps.Clone(s.panes),
		blocks:    make(map[string]*rexBlockState, len(s.blocks)),
	})
	if cloned.panes == nil {
		cloned.panes = make(map[string]worktreePanes)
	}
	for id, block := range s.blocks {
		if block != nil {
			cloned.blocks[id] = block.clone()
		}
	}
	return cloned
}

func (s *rexSnapshot) process(_ context.Context, block string, out *terminalProcess) error {
	state, ok := s.blocks[block]
	if !ok {
		return fmt.Errorf("terminal block %s not found", block)
	}
	if state.processErr != nil {
		return state.processErr
	}
	*out = state.process
	return nil
}

func (s *rexSnapshot) statuses(_ context.Context, block string) ([]programStatus, error) {
	state, ok := s.blocks[block]
	if !ok {
		return nil, fmt.Errorf("terminal block %s not found", block)
	}
	if state.statusErr != nil {
		return nil, state.statusErr
	}
	return state.statusSlice(), nil
}

func (s *rexSnapshot) worktreePanes(_ context.Context) (map[string]worktreePanes, error) {
	return s.panes, nil
}

func fetchRexSnapshot(ctx context.Context, run batchRun) (*rexSnapshot, error) {
	if run.session == "" {
		return newEmptyRexSnapshot(""), nil
	}
	var raw rawRexSnapshot
	err := run.call(ctx, &raw, "do", "-s", run.session, "--autostart=false", "--json", "-e", rexSnapshotScript)
	if err != nil {
		return nil, err
	}
	return buildRexSnapshot(run.session, raw), nil
}

func newEmptyRexSnapshot(sessionID string) *rexSnapshot {
	return new(rexSnapshot{
		sessionID: sessionID,
		panes:     make(map[string]worktreePanes),
		blocks:    make(map[string]*rexBlockState),
	})
}

func buildRexSnapshot(sessionID string, raw rawRexSnapshot) *rexSnapshot {
	snapshot := new(rexSnapshot{
		sessionID: sessionID,
		revision:  raw.Revision,
		panes:     panesFromRexWindows(raw.Windows),
		blocks:    make(map[string]*rexBlockState, len(raw.Blocks)),
	})
	for id, entry := range raw.Blocks {
		snapshot.blocks[id] = buildRexBlockState(entry)
	}
	return snapshot
}

func buildRexBlockState(raw rawRexBlockSnapshot) *rexBlockState {
	state := new(rexBlockState{
		statuses: make(map[string]programStatus),
	})
	if raw.Process != nil {
		state.process = *raw.Process
	}
	if raw.ProcessErr != "" {
		state.processErr = errors.New(raw.ProcessErr)
	}
	if raw.Status != nil {
		for _, record := range raw.Status.Records {
			state.statuses[record.ID] = record
		}
	}
	if raw.StatusErr != "" {
		state.statusErr = errors.New(raw.StatusErr)
	}
	return state
}

func panesFromRexWindows(windows []rawRexViewWindow) map[string]worktreePanes {
	tabs := make(map[string]worktreePanes)
	for _, window := range windows {
		for _, block := range window.Blocks {
			if block.Creator == "com.superlogical.terminal" {
				panes := tabs[window.Label]
				panes.add(block.ID, block.Label)
				tabs[window.Label] = panes
			}
		}
	}
	return tabs
}

func isActiveTimberAgent(status programStatus) bool {
	if status.State != "working" {
		return false
	}
	return strings.HasPrefix(status.ID, "timber-agent-")
}
