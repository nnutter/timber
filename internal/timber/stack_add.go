package timber

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

type stackView struct {
	Trunk         string            `json:"trunk"`
	CurrentBranch string            `json:"currentBranch"`
	Branches      []stackViewBranch `json:"branches"`
}

type stackViewBranch struct {
	Name        string `json:"name"`
	Head        string `json:"head"`
	Base        string `json:"base"`
	IsCurrent   bool   `json:"isCurrent"`
	IsMerged    bool   `json:"isMerged"`
	IsQueued    bool   `json:"isQueued"`
	NeedsRebase bool   `json:"needsRebase"`
}

func stackAdd(ctx context.Context, runtime Runtime, input io.Reader, output io.Writer, rawName string, reporters CreateReporters) (string, error) {
	if err := validateCreateReporters(reporters); err != nil {
		return "", err
	}
	repo, repository, parent, err := resolveCurrentManagedWorktree(runtime)
	if err != nil {
		return "", err
	}
	parentBranch := parent.branchName()
	branchName, err := resolveStackAddBranchName(runtime, repository, repo.Name, rawName, parentBranch)
	if err != nil {
		return "", err
	}

	_, inStack, err := probeStackView(ctx, runtime, parent.Path)
	if err != nil {
		return "", err
	}

	created, err := createLocalBranchWorktree(runtime, repository, repo.Name, branchName, parentBranch)
	if err != nil {
		return "", err
	}
	if _, err := finalizeCreatedWorktree(ctx, runtime, input, output, created, reporters); err != nil {
		rollbackCreatedWorktrees(repository, []createdWorktree{created})
		return "", err
	}
	if err := registerAddedStackBranch(ctx, runtime, repository, parent.Path, parentBranch, branchName, inStack); err != nil {
		rollbackCreatedWorktrees(repository, []createdWorktree{created})
		return "", err
	}
	return created.path, nil
}

func resolveStackAddBranchName(runtime Runtime, repository *Repository, repoName, rawName, parentBranch string) (string, error) {
	if strings.Contains(rawName, "@") {
		return "", fmt.Errorf("stack branch %q must not include @<repo>", rawName)
	}
	branchName := rawName
	if branchName == "" {
		var err error
		branchName, err = runtime.resolveCreateWorktreeName(repository, repoName, "")
		if err != nil {
			return "", err
		}
	}
	if err := ValidateWorktreeName(branchName); err != nil {
		return "", err
	}
	if branchName == parentBranch {
		return "", fmt.Errorf("stack branch %q matches the current branch", branchName)
	}
	return branchName, nil
}

func registerAddedStackBranch(ctx context.Context, runtime Runtime, repository *Repository, parentPath, parentBranch, branchName string, inStack bool) error {
	if inStack {
		_, err := runGhStack(ctx, runtime, parentPath, "add", branchName)
		return err
	}
	base, err := stackTrunkBranch(repository, parentBranch, "")
	if err != nil {
		return err
	}
	_, err = runGhStack(ctx, runtime, parentPath, "init", "--base", base, parentBranch, branchName)
	return err
}

// probeStackView queries `gh stack view --json` in dir. It distinguishes a
// repository/branch that is simply not in a stack from a missing `gh` binary
// or uninstalled `gh stack` extension so callers can fail fast.
func probeStackView(ctx context.Context, runtime Runtime, dir string) (stackView, bool, error) {
	command := runtime.command(ctx, "gh", "stack", "view", "--json")
	command.Dir = dir
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if isGhStackUnavailable(err, stderr.String(), stdout.String()) {
			return stackView{}, false, formatGhStackError([]string{"view"}, err, stdout.String(), stderr.String())
		}
		return stackView{}, false, nil
	}
	var view stackView
	if err := json.Unmarshal(stdout.Bytes(), &view); err != nil {
		return stackView{}, false, fmt.Errorf("decode gh stack view: %w", err)
	}
	return view, len(view.Branches) > 0, nil
}

func isGhStackUnavailable(err error, stderr, stdout string) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	combined := strings.ToLower(stderr + "\n" + stdout)
	return strings.Contains(combined, `unknown command "stack"`) ||
		strings.Contains(combined, "extension") && strings.Contains(combined, "install")
}
