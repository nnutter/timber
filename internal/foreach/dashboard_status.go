package foreach

import (
	"context"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"

	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/timber"
)

type paneStatus struct {
	state  string
	detail string
	agent  string
}

type worktreeStatus struct {
	repo    string
	agent   paneStatus
	command paneStatus
}

func observeWorktrees(ctx context.Context, observer paneObserver, members []timber.WorktreeRef, legacyAgents map[string]string) ([]worktreeStatus, error) {
	panes, err := observer.worktreePanes(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]worktreeStatus, len(members))
	var workers sync.WaitGroup
	for i, member := range members {
		workers.Go(func() {
			target := panes[member.Repo]
			if target.agent == "" {
				target.agent = legacyAgentBlock(legacyAgents, member.Path)
			}
			rows[i] = worktreeStatus{
				repo:    member.Repo,
				agent:   observeAgent(ctx, observer, target.agent, member.Path),
				command: observeCommand(ctx, observer, target.command),
			}
		})
	}
	workers.Wait()
	return rows, nil
}

func legacyAgentBlock(agents map[string]string, directory string) string {
	if len(agents) == 0 {
		return ""
	}
	for _, agent := range AgentNames() {
		if block := agents[agentStatusID(agent, directory)]; block != "" {
			return block
		}
	}
	return ""
}

func observeAgent(ctx context.Context, observer paneObserver, block, directory string) paneStatus {
	if block == "" {
		return paneStatus{state: "idle"}
	}
	var process terminalProcess
	if err := observer.process(ctx, block, &process); err != nil {
		return paneStatus{state: "unknown"}
	}
	if !process.running() {
		return paneStatus{state: "exited"}
	}
	records, err := observer.statuses(ctx, block)
	if err != nil {
		return paneStatus{state: "unknown"}
	}
	lifecycle, reported := agentRecords(records)
	switch lifecycle.State {
	case "done":
		return paneStatus{state: "exited"}
	case "error":
		return paneStatus{state: "error"}
	}
	name := agentName(lifecycle.ID, directory)
	if state, ok := observer.agentState(ctx, block); ok {
		return paneStatus{state: state, agent: name}
	}
	if reported.State != "" {
		return paneStatus{state: reported.State, agent: name}
	}
	return paneStatus{state: "running", agent: name}
}

func agentName(id, directory string) string {
	for _, name := range AgentNames() {
		if agentStatusID(name, directory) == id {
			return name
		}
	}
	return ""
}

func agentRecords(records []programStatus) (programStatus, programStatus) {
	var lifecycle, reported programStatus
	for _, record := range records {
		if strings.HasPrefix(record.ID, "timber-agent-") {
			if !record.Updated.Before(lifecycle.Updated) {
				lifecycle = record
			}
			continue
		}
		if record.App == "timber" {
			continue
		}
		if !record.Updated.Before(reported.Updated) {
			reported = record
		}
	}
	// Rex retains records from earlier processes when a pane is reused.
	if reported.Updated.Before(lifecycle.Updated) {
		reported = programStatus{}
	}
	return lifecycle, reported
}

func observeCommand(ctx context.Context, observer paneObserver, block string) paneStatus {
	if block == "" {
		return paneStatus{state: "idle"}
	}
	records, err := observer.statuses(ctx, block)
	if err != nil {
		return paneStatus{state: "unknown", detail: err.Error()}
	}
	for _, record := range records {
		if record.ID == "timber" {
			return paneStatus{state: record.State, detail: record.Message}
		}
	}
	return paneStatus{state: "idle"}
}

func renderWorktrees(rows []worktreeStatus, jobs []job, queue, starting []queuedItem, selection worktreeSelection, focused bool) string {
	table := display.NewOutputTable("Send", "Worktree", "Agent", "Command", "Command error").BorderRow(true)
	for index, row := range rows {
		agent := agentStatus(row, queue, starting)
		command := commandStatus(row, jobs, queue, starting)
		detail := "none"
		if command.detail != "" {
			detail = ansi.Strip(command.detail)
		}
		table.Row(selection.marker(index, row.repo, focused), row.repo, renderPaneStatus(agent.state), renderPaneStatus(command.state), detail)
	}
	return table.String()
}

func agentStatus(row worktreeStatus, queue, starting []queuedItem) paneStatus {
	if hasQueuedItem(starting, row.repo, true) {
		return paneStatus{state: "working", agent: row.agent.agent}
	}
	if hasQueuedItem(queue, row.repo, true) {
		return paneStatus{state: "queued", agent: row.agent.agent}
	}
	return row.agent
}

func commandStatus(row worktreeStatus, jobs []job, queue, starting []queuedItem) paneStatus {
	if hasQueuedItem(starting, row.repo, false) {
		return paneStatus{state: "working"}
	}
	if hasQueuedItem(queue, row.repo, false) {
		return paneStatus{state: "queued"}
	}
	return jobCommandStatus(row, jobs)
}

func jobCommandStatus(row worktreeStatus, jobs []job) paneStatus {
	for _, item := range jobs {
		if item.agent {
			continue
		}
		if item.repo != row.repo {
			continue
		}
		if !item.done {
			return paneStatus{state: "working"}
		}
		if item.sent {
			return paneStatus{state: "sent"}
		}
		if item.err == nil {
			break
		}
		if item.result != "" {
			if row.command.state != "error" {
				break
			}
			if !strings.HasPrefix(item.err.Error(), row.command.detail) {
				break
			}
		}
		return paneStatus{state: "error", detail: item.err.Error()}
	}
	return row.command
}

func renderPaneStatus(state string) string {
	switch state {
	case "error", "blocked", "unknown":
		return display.WarningStyle.Render(state)
	case "done":
		return display.StatusStyle.Render(state)
	default:
		return state
	}
}
