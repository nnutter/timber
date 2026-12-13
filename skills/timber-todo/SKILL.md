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
- Keep completed items in the list until you prune them.

## Prune completed items

Remove completed items when the list gets long.
Run `timber todo prune` with the same selectors as `timber todo`.

```bash
timber todo prune                            # repository list
timber todo prune @timber                    # registered repository
timber todo prune --worktree                 # current worktree
timber todo prune feature/login@timber --worktree
timber todo prune --both --dry-run           # preview both lists
```

- A completed item is removed with the lines nested under it: notes and completed children.
- A completed item with an open item under it stays in the list and is reported.
  Resolve the open child first, then prune again.
- Blank lines between items stay in place.
- `-n`/`--dry-run` lists the items that would be removed and writes nothing.
- A missing TODO file is not created.
- A worktree named `prune` needs a qualified selector, such as `timber todo prune@timber --worktree`.
