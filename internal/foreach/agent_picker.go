package foreach

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type agentPicker struct {
	query   textinput.Model
	matches []string
	cursor  int
}

func newAgentPicker(width int) *agentPicker {
	query := textinput.New()
	query.Prompt = "/ "
	query.Placeholder = "Filter agents"
	query.SetWidth(max(1, width-2))
	return new(agentPicker{query: query, matches: AgentNames()})
}

func (p *agentPicker) move(delta int) {
	if count := len(p.matches); count > 0 {
		p.cursor = (p.cursor + delta + count) % count
	}
}

func (p *agentPicker) refreshMatches() {
	query := strings.ToLower(strings.TrimSpace(p.query.Value()))
	var prefixes, substrings []string
	for _, name := range AgentNames() {
		if strings.HasPrefix(name, query) {
			prefixes = append(prefixes, name)
		} else if strings.Contains(name, query) {
			substrings = append(substrings, name)
		}
	}
	p.matches = append(prefixes, substrings...)
	p.cursor = 0
}

func (p *agentPicker) selected() string {
	if len(p.matches) == 0 {
		return ""
	}
	return p.matches[p.cursor]
}

func (p *agentPicker) update(message tea.Msg) tea.Cmd {
	before := p.query.Value()
	var cmd tea.Cmd
	p.query, cmd = p.query.Update(message)
	if p.query.Value() != before {
		p.refreshMatches()
	}
	return cmd
}

func (p *agentPicker) view(height int) string {
	lines := []string{"Choose agent", "", p.query.View(), ""}
	if len(p.matches) == 0 {
		lines = append(lines, "No matching agents")
	} else {
		visible := max(1, height-6)
		first := max(0, p.cursor-visible+1)
		last := min(len(p.matches), first+visible)
		for i := first; i < last; i++ {
			marker := "  "
			if i == p.cursor {
				marker = "› "
			}
			lines = append(lines, marker+p.matches[i])
		}
	}
	lines = append(lines, "", "↑/↓ choose   enter send   esc cancel")
	return strings.Join(lines, "\n")
}
