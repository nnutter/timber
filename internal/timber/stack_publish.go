package timber

import (
	"context"
	"fmt"
	"io"
)

// StackPushOptions configures `timber stack push`.
type StackPushOptions struct {
	Remote   string
	NoAtomic bool
}

// StackSubmitOptions configures `timber stack submit`.
type StackSubmitOptions struct {
	Auto     bool
	Open     bool
	Draft    bool
	Remote   string
	NoAtomic bool
}

func stackPush(ctx context.Context, runtime Runtime, stdin io.Reader, stdout, stderr io.Writer, options StackPushOptions) error {
	_, _, worktree, err := resolveCurrentManagedWorktree(runtime)
	if err != nil {
		return err
	}
	args := []string{"push"}
	if options.Remote != "" {
		args = append(args, "--remote", options.Remote)
	}
	if options.NoAtomic {
		args = append(args, "--no-atomic")
	}
	return runGhStackInteractive(ctx, runtime, worktree.Path, stdin, stdout, stderr, args...)
}

func stackSubmit(ctx context.Context, runtime Runtime, stdin io.Reader, stdout, stderr io.Writer, options StackSubmitOptions) error {
	_, repository, worktree, err := resolveCurrentManagedWorktree(runtime)
	if err != nil {
		return err
	}
	_, inStack, err := probeStackView(ctx, runtime, worktree.Path)
	if err != nil {
		return err
	}
	if !inStack {
		branch := worktree.branchName()
		base, err := stackTrunkBranch(repository, branch, "")
		if err != nil {
			return err
		}
		if _, err := runGhStack(ctx, runtime, worktree.Path, "init", "--base", base, branch); err != nil {
			return err
		}
	}

	args := stackSubmitArgs(options)
	return runGhStackInteractive(ctx, runtime, worktree.Path, stdin, stdout, stderr, args...)
}

func stackSubmitArgs(options StackSubmitOptions) []string {
	args := []string{"submit"}
	if options.Auto {
		args = append(args, "--auto")
	}
	if options.Open {
		args = append(args, "--open")
	}
	if options.Draft {
		args = append(args, "--draft")
	}
	if options.Remote != "" {
		args = append(args, "--remote", options.Remote)
	}
	if options.NoAtomic {
		args = append(args, "--no-atomic")
	}
	return args
}

// runGhStackInteractive runs `gh stack <args...>` with stdio attached so
// progress output and interactive prompts pass straight through to the caller.
func runGhStackInteractive(ctx context.Context, runtime Runtime, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	ghArgs := make([]string, 0, 1+len(args))
	ghArgs = append(ghArgs, "stack")
	ghArgs = append(ghArgs, args...)
	command := runtime.command(ctx, "gh", ghArgs...)
	command.Dir = dir
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		operation := "gh stack"
		if len(args) > 0 {
			operation = "gh stack " + args[0]
		}
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}
