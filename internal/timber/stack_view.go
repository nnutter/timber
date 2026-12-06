package timber

import (
	"context"
	"fmt"
)

// StackView holds the parsed output of `gh stack view --json`.
type StackView struct {
	Trunk         string            `json:"trunk"`
	CurrentBranch string            `json:"currentBranch"`
	Branches      []StackViewBranch `json:"branches"`
}

// StackViewBranch describes one branch layer in `gh stack view --json`.
type StackViewBranch struct {
	Name        string       `json:"name"`
	Head        string       `json:"head"`
	Base        string       `json:"base"`
	IsCurrent   bool         `json:"isCurrent"`
	IsMerged    bool         `json:"isMerged"`
	IsQueued    bool         `json:"isQueued"`
	NeedsRebase bool         `json:"needsRebase"`
	PR          *StackViewPR `json:"pr,omitempty"`
}

// StackViewPR holds pull request metadata for one stack layer.
type StackViewPR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
}

func stackViewForCurrentWorktree(ctx context.Context, runtime Runtime) (StackView, error) {
	_, _, worktree, err := resolveCurrentStackWorktree(runtime)
	if err != nil {
		return StackView{}, err
	}
	view, inStack, err := probeStackView(ctx, runtime, worktree.Path)
	if err != nil {
		return StackView{}, err
	}
	if !inStack {
		return StackView{}, fmt.Errorf("worktree %q is not part of a gh stack", worktree.Name)
	}
	return view, nil
}
