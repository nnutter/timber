---
name: timber
description: Manage Git worktrees with the Timber CLI.
---

# Timber

Use Timber to register bare repositories and create, inspect, and remove branch-attached Git worktrees.
This is `github.com/nnutter/timber`, not a logging service.
For detailed checklist editing, use the separate `timber-todo` skill.

## When to use

- Create an isolated checkout for a task or locate an existing worktree.
- Inspect worktree status and TODO progress across registered repositories.
- Search the fetched `origin/HEAD` of registered repositories for file content.
- Clean up a specific finished worktree after confirming what will be removed.
- Open a pull request for a worktree branch when the user asks for one.
- Bump the newest semantic version tag of a repository, and create a draft GitHub release for it, when the user asks for a release tag.
- Do not use for detached worktrees, or for Git hosting work beyond creating a pull request or a draft release (review or merge).

## Prerequisites and configuration

- `timber` and Git must be on `PATH`.
  Install Timber with `go install github.com/nnutter/timber@latest` (requires a compatible Go toolchain; see the repository's `go.mod`), or from a signed release with `packslip install github.com/nnutter/timber` (mise: `mise use -g packslip:github.com/nnutter/timber`).
  Verify with `timber --help`.
- Remote registration and worktree creation need access to the origin; creation fetches origin even when reusing an existing local branch.
  Use the user's existing Git authentication.
  Never embed credentials.
- `gh` authenticated to GitHub is optional for `list --pr` and automatic mise trust / hk eligibility checks.
  `timber bump --release` needs it.
- `timber pr create` needs a GitHub token for `github.com`.
  It reads `GH_TOKEN`, then `GITHUB_TOKEN`, then the credential that `gh auth login` stored in the system keyring.
  Timber never reads a token from a configuration file, and never accepts one on a command line.
  Do not write a secret into a Timber or gh configuration file.
  On a machine without a keyring, such as a headless server or CI, set `GH_TOKEN`.
- `timber config show` prints settings and creates the configuration file if absent:
  `$XDG_CONFIG_HOME/timber/config.toml`, falling back to
  `~/.config/timber/config.toml`. `timber config get`, `set`, `append`, and `remove` read and change one setting by name; `show` prints them all.
  `timber config append strip_github_owners <login>` records a GitHub owner whose repositories `repo add` and `repo import` register under the short name instead of `owner/repo`; `timber config remove strip_github_owners <login>` removes the owner.
  An explicit `--name` still wins, and other hosts keep their grouping.
- Bare repositories live at `$TIMBER_WORKTREE_ROOT/<repo-name>/.git` (fallback `~/worktrees/<repo-name>/.git`). `TIMBER_WORKTREE_ROOT` overrides the default `~/worktrees` checkout root.
  Preserve the user's environment.
- A registered repository records `push.default=current`, so `git push` sends the checked-out branch to the same-named branch on the remote.
  A managed branch tracks the repository's default branch, which names the pull request base.
  Never remove a branch's upstream to make pushing safe; the upstream is the design.
- Each managed worktree uses its own Git hooks directory at `<git-dir>/hooks`.
  Timber copies the shared hooks first and sets `core.hooksPath` only when no Git scope sets it, so an existing hook manager keeps control.
  `create` and `switch` apply this setting; a `switch` that cannot apply it exits non-zero.
- Automatic mise trust and hk installation default to disabled.
  Do not enable them without approval: they permit repository-defined code execution.
  Already-enabled settings still apply to headless creation.
  Non-interactive creation does not ask setup questions.

## How to run

Use the terminal tool (or the host agent's equivalent command runner), invoking `timber` directly rather than relying on the interactive zsh `t` function.
For example: `terminal(command="timber list --json")`.
All commands below are terminal commands.
Replace example selectors with names returned by `timber repo list` and `timber list --json`.

```bash
# Discover registrations and checkouts without a picker.
timber repo list
timber repo list --json
timber list --json
timber list @owner/repo --json

# Search the fetched origin/HEAD of every repository or the named ones.
timber repo grep -n 'pattern'
timber repo grep -n 'pattern' --repo owner/repo -- '*.go'
# Refresh origin/HEAD first when the search must see new commits.
timber repo grep 'pattern' --fetch

# Only if registration is needed and authorized:
timber repo add owner/repo
# Create a local repository without a remote, with one empty commit:
timber repo init demo -b main

# Create an explicitly named worktree.
timber create feature/login@owner/repo
# Or choose an exact checkout path (quote paths containing spaces):
timber create feature/custom@owner/repo ../checkout
# Override the base/upstream when needed:
timber create feature/fix@owner/repo --upstream origin/main

# Inspect; --pr additionally requires gh and GitHub access.
timber list @owner/repo --json
timber list @owner/repo --pr --json

# Resolve per-worktree notes without opening an editor.
timber todo feature/login@owner/repo --worktree --path
timber todo feature/login@owner/repo --worktree --json
# Resolve the repository-wide list directly or through a worktree.
timber todo @owner/repo --path
timber todo feature/login@owner/repo --path
timber todo --json
# Remove completed items; an item with an open child stays and is reported.
timber todo prune --worktree --dry-run

# Open a GitHub pull request for a branch (pushes first if fast-forwardable; title is required).
timber pr create feature/login@owner/repo --title "Add login" --body "Adds login."
# Merge somewhere other than the branch's upstream, or open a draft:
timber pr create feature/login@owner/repo --title "Add login" --base develop --draft
# Enable GitHub auto-merge (uses the repository's allowed merge strategy unless --merge-method is set):
timber pr create feature/login@owner/repo --title "Add login" --auto-merge --merge-method squash

# Tag the fetched tip of origin's default branch and push the tag.
timber bump --patch @owner/repo
# Use the repository of the current worktree.
timber bump --patch
# Create a draft GitHub release for the new tag, without opening a browser.
timber bump --minor --release --no-open @owner/repo

# Preview cleanup before proposing any deletion.
timber prune @owner/repo --dry-run
# Only after approval for this exact worktree and its branch:
timber remove feature/login@owner/repo

# Move a worktree checkout to another path:
timber move feature/login@owner/repo ../login
```

## Procedure

1. Discover the registered repository and existing worktrees.
   Use the full registered name (possibly `owner/repo`), not a guessed short alias.
   A selector is `<worktree>@<repo>`; `@<repo>` pins repository-only operations.
   Explicit qualification avoids interactive pickers and name ambiguity.
1. Reuse an appropriate existing checkout or create the approved branch.
   The worktree name equals the branch for Timber-created worktrees and cannot contain `@`.
   Inspect stderr warnings as well as the exit code; setup failures can leave a successfully created checkout.
1. Read the path printed by `create`, or the `path` in `list --json`.
   Do not reconstruct it: custom paths and manually linked worktrees exist.
   Set the terminal working directory explicitly for subsequent calls; the CLI cannot change the parent agent's working directory.
1. Work in that checkout.
   Verify with `git status --short --branch` and `timber list @owner/repo --json`.
   Treat `statusError: true` as unknown status, not permission to delete.
   JSON also includes `clean`, `merged`, `upstream`, `ahead`, `behind`, `todoDone`, and `todoTotal`.
1. For a pull request, only when the user asks for one.
   Verify the branch and its commits first, then run `timber pr create` with an explicit selector, a `--title` that follows the repository's commit subject style, and a `--body` that explains why.
   It pushes the branch first when missing on GitHub or fast-forwardable without changing the upstream, fails without force-pushing if it cannot be fast-forwarded, and supports `github.com` remotes only.
   Report the printed URL.
1. For a release tag, use `@<repo>` to select the repository from any directory.
   From a managed worktree, the selector can be omitted.
   The command fetches from `origin` and tags `origin/HEAD`.
   Use `--no-push` only when the user wants a local tag.
   Use `--release` only when the user wants a draft release.
1. For cleanup, inspect Git status, preserve needed commits/files/notes, and show the scoped `prune --dry-run` result before requesting approval.
   `prune` removes clean, merged worktrees; `remove` also deletes the branch.
   Never infer user approval from `merged`, and never retry with `--force` merely because normal removal refused.
   Move the runner outside a checkout before deleting it.
   Re-list afterward and verify only approved targets vanished.

## Pitfalls and limitations

- `pr create` pushes the branch first when GitHub does not have it yet or when GitHub's commit can be fast-forwarded to the worktree's commit; it does not force-push, change the worktree or its upstream, or open a browser.
  A branch on GitHub that cannot be fast-forwarded fails without pushing.
  The request always names a base repository and a base branch, because GitHub otherwise picks a base, and from a fork it can pick the fork's source repository.
  The repository comes from the branch's upstream remote, so a branch that tracks `upstream/master` opens the pull request on the `upstream` remote's GitHub repository.
  The base branch is the branch's upstream branch, or `--base`.
  A branch that tracks its own name, or tracks no remote branch, needs `--base`.
  `--auto-merge` enables GitHub auto-merge after the pull request opens, selecting the first allowed merge strategy from the repository (`merge`, `squash`, then `rebase`) unless `--merge-method` names one.
  `--auto-merge` cannot be combined with `--draft`, and `--merge-method` requires `--auto-merge`.
  Only `github.com` hosts are supported.
- `list` and `prune` default to every registered repository: always qualify cleanup with `@<repo>`. `repo remove`, `repo rename`, `repo import`, and `repo fix` are broader operations requiring explicit approval. `repo fix` moves bare repositories into the worktree root, rewrites worktree links, and records `push.default=current`.
  Import relocates existing clean checkouts and requires a `trash`
  CLI.
  Do not use import as simple registration.
- A repository created with `repo init` has no `origin`, so its worktree branches have no upstream and `remove` refuses them without `--force`.
  Add a remote, then fetch, before relying on upstream or pull request status.
- Detached worktrees are not managed.
  Names for manually linked checkouts can change when collisions appear; rediscover before acting.
- `move` relocates a checkout with `git worktree move`; the destination must not exist and must not sit inside the worktree.
  A Timber-managed worktree keeps its name at the new path; a manually linked worktree re-derives its name from the new path's basename.
- The zsh wrapper `t` supplies shell integration and `cd` behavior.
  Do not assume `timber switch` changes the agent runner's working directory, and avoid interactive pickers in unattended sessions.
- `todo --path` and `todo --json` create a missing TODO file inside the Git directory.
  By default the file is `TODO.md` in the common Git directory; with `--worktree`, it is `TODO.md` in the worktree's Git directory.
  In a main checkout, both scopes use the same file.
  Use `@<repo>` to select the repository directly or a worktree selector to identify it through a worktree.
  Repository TODO items do not affect status counts for linked worktrees.
  `timber remove` requires `--force` to remove a worktree with unresolved TODO items.
  Resolve the path instead of writing a checkout-root TODO.md.
  Notes are local Git state, not committed source; preserve worktree notes before removal.
- `bump` fetches branches and tags from `origin` and tags `origin/HEAD`.
  It requires a configured `origin` and pushes the tag unless `--no-push` is set.
  Tags belong to the repository, so several worktrees see the same tag.
  The highest tag can be on another branch, so check the refs first when the answer matters.
  `--pattern` limits candidates; a pattern that matches no tag is an error.
- `repo grep` searches the stored `origin/HEAD` of each repository; it fetches only with `--fetch`.
  Pathspecs are `git grep` pathspecs, and binary files are skipped.
  A named repository without `origin/HEAD` is an error; when it searches all repositories, it warns and skips that one.
  `--which` prints only the names of repositories with matches, once each.
  No matches exits 0.
- A failed create can leave a worktree behind (for example after optional setup fails).
  Re-list before retrying; do not force-remove it automatically.

## Verification

Confirm the expected repository, name, and real checkout path in `list --json`; check the branch with Git inside that checkout.
After `pr create`, confirm the printed URL is a pull request for the intended repository, branch, and base.
After `bump`, confirm the printed tag is on the intended commit and, when reported, that the draft release URL names the right repository.
After approved removal, confirm that selector is absent and unrelated worktrees remain.
Report the path/branch and any warnings, not merely the command's exit status.
