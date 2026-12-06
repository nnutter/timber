package foreach

import (
	"context"
	"fmt"
	"os"
	"strings"
)

const (
	agentPaneLabel   = "Timber agent"
	commandPaneLabel = "Timber command"
	batchLabelSuffix = " (batch)"
)

type worktreePanes struct {
	agent   string
	command string
	anchor  string
}

func (p *worktreePanes) add(id, label string) {
	if p.anchor == "" {
		p.anchor = id
	}
	switch label {
	case agentPaneLabel:
		p.agent = id
	case commandPaneLabel:
		p.command = id
	default:
		// Command panes created before role labels already have a dispatch socket.
		if p.command == "" {
			if _, err := os.Stat(commandTabSocket(id)); err == nil {
				p.command = id
			}
		}
	}
}

func findWorktreePanes(ctx context.Context, run batchRun) (map[string]worktreePanes, error) {
	if run.session == "" {
		return nil, nil
	}
	if run.herdr.active() {
		return run.herdr.worktreePanes(ctx, run.session)
	}
	var layout struct {
		Windows []struct {
			Label  string `json:"label"`
			Layers []struct {
				Blocks []struct {
					ID      string `json:"block_id"`
					Label   string `json:"label"`
					Creator string `json:"creator_name"`
				} `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	if err := run.call(ctx, &layout, "window", "ls", "-s", run.session, "--json"); err != nil {
		return nil, err
	}
	tabs := make(map[string]worktreePanes)
	for _, window := range layout.Windows {
		for _, layer := range window.Layers {
			for _, block := range layer.Blocks {
				if block.Creator == "com.superlogical.terminal" {
					panes := tabs[window.Label]
					panes.add(block.ID, block.Label)
					tabs[window.Label] = panes
				}
			}
		}
	}
	return tabs, nil
}

func findBatchSession(ctx context.Context, run batchRun, label, agent string) (string, error) {
	session, err := locateBatchSession(ctx, run, label, agent)
	if err != nil {
		return "", err
	}
	if session.id == "" {
		return "", nil
	}
	if !session.legacy {
		return session.id, nil
	}
	for _, block := range session.agents {
		if err := run.call(ctx, nil, "block", "rename", "-s", session.id, block, agentPaneLabel); err != nil {
			return "", err
		}
	}
	return session.id, run.call(ctx, nil, "session", "rename", session.id, label)
}

type batchSession struct {
	id     string
	legacy bool
	agents map[string]string
}

type listedSession struct {
	ID    string `json:"session_id"`
	Label string `json:"label"`
}

func locateBatchSession(ctx context.Context, run batchRun, label, agent string) (batchSession, error) {
	if run.herdr.active() {
		id, err := run.herdr.findWorkspace(ctx, label)
		return batchSession{id: id}, err
	}
	var listing struct {
		Sessions []listedSession `json:"sessions"`
	}
	if err := run.call(ctx, &listing, "session", "ls", "--json"); err != nil {
		return batchSession{}, err
	}
	current, err := rexSessionID(listing.Sessions, label, true)
	if err != nil {
		return batchSession{}, err
	}
	if current != "" {
		return batchSession{id: current}, nil
	}
	base := strings.TrimSuffix(label, batchLabelSuffix)
	legacy, err := legacyAgentSession(ctx, run, listing.Sessions, base, agent)
	if err != nil {
		return batchSession{}, err
	}
	if legacy.id != "" {
		return legacy, nil
	}
	id, err := rexSessionID(listing.Sessions, base, false)
	return batchSession{id: id, legacy: true}, err
}

func legacyAgentSession(ctx context.Context, run batchRun, sessions []listedSession, base, selected string) (batchSession, error) {
	names := AgentNames()
	if selected != "" {
		names = []string{selected}
	}
	var legacy batchSession
	for _, agent := range names {
		id, err := rexSessionID(sessions, base+" ("+agent+")", true)
		if err != nil {
			return batchSession{}, err
		}
		if id == "" {
			continue
		}
		run.session = id
		active, err := findAgents(ctx, run)
		if err != nil {
			return batchSession{}, err
		}
		if len(active) == 0 {
			continue
		}
		if legacy.id != "" {
			// Several different agents are live. Wait for an explicit choice.
			return batchSession{}, nil
		}
		legacy = batchSession{id: id, legacy: true, agents: active}
	}
	return legacy, nil
}

func rexSessionID(sessions []listedSession, label string, unique bool) (string, error) {
	var id string
	for _, session := range sessions {
		if session.Label != label {
			continue
		}
		if id == "" {
			id = session.ID
			continue
		}
		if unique {
			return "", fmt.Errorf("multiple Rex sessions named %q", label)
		}
		// Older Timber versions could leave multiple command sessions with this label.
		id = min(id, session.ID)
	}
	return id, nil
}

func batchLabel(name string) string {
	return "timber foreach " + name + batchLabelSuffix
}
