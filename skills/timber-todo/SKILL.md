---
name: timber-todo
description: Track Timber worktree and repository TODO lists. Use when managing task lists for a worktree or its repository.
---

# Timber TODO

Each Timber worktree has a `TODO.md` in its Git directory.
Each repository has a shared `TODO.md` in its common Git directory.
In a main checkout, the two scopes use the same file.
These notes do not pollute the checkout.
Repository TODO items do not affect status counts for linked worktrees.

## Locate the TODO file

Use `@<repo>` from anywhere, or run without a selector inside the worktree.

```bash
timber todo --path                           # current worktree's repository
timber todo @timber --path                    # registered repository
timber todo feature/login@timber --path       # selected worktree's repository
timber todo --worktree --path                 # current worktree
timber todo feature/login --worktree --path   # another worktree
timber todo feature/login@timber --worktree --path
```

This prints the absolute path of the selected TODO file.
A missing or empty file is initialized with a pull request stack template.
With a worktree selector, Timber uses the worktree's repository by default.
Both `--worktree` and `--both` require a worktree selector or a current worktree.
Run `timber todo --both` to open both lists in the same editor invocation.
Do not guess the path; always resolve it with `--path` first.

## Edit items as Markdown checkboxes

List pull requests from bottom to top in the proposed stack.
Use top-level items for pull requests, nested items for their commits, and items nested under a commit for its notes or tasks.

```markdown
- [ ] Add a command to validate Git history
  - [ ] Add the check command
    - [x] Decide which trailers are required
```

- `- [ ]` marks an open item.
- `- [x]` marks a completed item.
- Keep one item per line; add new items by appending lines.
- Mark each TODO item `- [x]` when you complete it.
- Keep completed items in the list.
