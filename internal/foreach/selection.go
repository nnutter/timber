package foreach

import "github.com/nnutter/timber/internal/timber"

type worktreeSelection struct {
	disabled map[string]bool
	cursor   int
}

func (s worktreeSelection) marker(index int, repo string, focused bool) string {
	box := "[x]"
	if s.disabled[repo] {
		box = "[ ]"
	}
	if focused {
		if s.cursor == index {
			return "> " + box
		}
	}
	return "  " + box
}

func (s worktreeSelection) setAll(members []timber.WorktreeRef, enabled bool) {
	clear(s.disabled)
	if enabled {
		return
	}
	for _, member := range members {
		s.disabled[member.Repo] = true
	}
}

func (s worktreeSelection) targets(members []timber.WorktreeRef) []timber.WorktreeRef {
	var targets []timber.WorktreeRef
	for _, member := range members {
		if !s.disabled[member.Repo] {
			targets = append(targets, member)
		}
	}
	return targets
}

func (s worktreeSelection) toggle(repo string) {
	if s.disabled[repo] {
		delete(s.disabled, repo)
	} else {
		s.disabled[repo] = true
	}
}
