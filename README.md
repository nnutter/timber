# timber

`timber` manages Git worktrees from registered bare repositories.

There is no required “main” worktree.
Repositories are stored as bare Git directories, and worktrees are created on demand under a shared root:

`<worktree-root>/<repo-name>/<worktree-name>/<repo-short-name>`

Repository names may be structured with `/` (e.g. `nnutter/timber`).
The worktree leaf keeps only the short name (the last segment).

Defaults:

- bare repos: `$TIMBER_WORKTREE_ROOT/<repo-name>/.git` (fallback: `~/worktrees/<repo-name>/.git`)
- worktrees: `$TIMBER_WORKTREE_ROOT/<repo-name>/<worktree-name>/<repo-short-name>` (fallback: `~/worktrees/<repo-name>/<worktree-name>/<repo-short-name>`)

Existing installs keep bare repositories under `$XDG_DATA_HOME/timber/repos` (fallback: `~/.local/share/timber/repos`). `timber repo fix` moves them into the worktree root and repairs linked worktrees.

For Timber-created worktrees, the worktree name and branch name are identical (including `/`).

Timber-created branches track the repository's default branch, so the upstream names the base branch of the worktree's pull request.
A plain `git push` would then push to that tracked branch, so each registered repository records `push.default=current`: `git push` sends the checked-out branch to the branch of the same name on the remote, and leaves tracking alone.
`timber repo add`, `repo init`, and `repo import` record the setting; `timber repo fix` records it in repositories registered before it existed.

Pass an optional second argument to create a worktree at an exact checkout path instead of using the shared root:

```bash
timber create feature/login@timber /path/to/checkout
timber create feature/login@timber ../checkout
timber create @timber ../checkout # generated name
```

Branch-attached worktrees created directly with Git are also visible when linked to a registered repository.
Other manual worktrees use their checkout directory name; conflicts within a repository are resolved by adding parent directory components until the name is unique, reserving Timber-created names.
For example, two `checkout` directories can become `one/checkout` and `two/checkout`.
These derived names can change when conflicting worktrees are added or removed.
Detached worktrees are not listed or managed.

Example:

- repo name: `timber`
- bare repo: `~/worktrees/timber/.git`
- branch: `nn/my-feature`
- worktree path: `~/worktrees/timber/nn/my-feature/timber`

Structured example (`t repo add nnutter/timber` defaults to the structured name; GitHub URLs keep `owner/repo`, other hosted paths keep their full grouping):

- repo name: `nnutter/timber`
- bare repo: `~/worktrees/nnutter/timber/.git`
- branch: `structured-names`
- worktree path: `~/worktrees/nnutter/timber/structured-names/timber`

Rename with `timber repo rename <old> <new>` to move between simple and structured names; standard-layout worktrees move with the repo.
Sorting `timber list --sort repo` orders by the full structured name, so the grouping prefix controls grouping.

Listing a GitHub owner with `timber config append strip_github_owners <login>` registers that owner's repositories under the short name instead: `timber repo add nnutter/timber` then becomes repo name `timber` at `~/worktrees/timber/.git`.
Explicit `--name` always wins, owner matching ignores case, and other hosts keep their full grouping.

Use `timber repo import <path>` to register an existing clean clone and recreate its worktrees (including the former main checkout) in this layout.
When invoked through the shell wrapper (`t repo import <path>`), the shell also `cd`s to `$HOME` after success.

Use `timber repo init <name>` to create a local repository without a remote.
It creates the bare repository with one empty commit on `main`, or on `-b`/`--initial-branch <branch>`, so worktrees can be created before the repository has any history.
Because there is no `origin`, created worktree branches have no upstream: `timber remove` allows removing a clean worktree whose head commit exists on another local branch, and requires `--force` otherwise.

## Demo

![timber worktree lifecycle](docs/demo/demo.gif)

Register a repository, create a worktree, inspect it with `list`, step inside it, and remove it again.
The still below shows `list` reporting a `merged`, `clean` worktree:

![timber list output](docs/demo/demo-list.png)

Prefer video? [docs/demo/demo.mp4](docs/demo/demo.mp4) shows the same run.
All three are generated from [docs/demo/demo.tape](docs/demo/demo.tape); re-render them with `mise run demo` after changing the tape.

## Installation

Install using Go,

```bash
go install github.com/nnutter/timber@latest
```

Install the latest signed release with packslip,

```bash
packslip install github.com/nnutter/timber
```

or let mise manage it:

```bash
mise use -g packslip:github.com/nnutter/timber
```

The first signed release establishes the packslip signer.
`packslip pin` prints the fingerprint from a downloaded bundle; pass it with `--pin` to fix the signer before the first install.

`timber` requires Git on `PATH`.

Install the Pi review extension and `timber-review` skill:

```bash
pi install https://github.com/nnutter/timber
```

Select and install the Timber skills for your agents with the skills CLI:

```bash
npx skills add https://github.com/nnutter/timber
```

## Configuration

`timber config show` prints every setting and creates the config file if absent.
The file is `$XDG_CONFIG_HOME/timber/config.toml` (fallback: `~/.config/timber/config.toml`).
The other subcommands read and change one setting by name: `get` prints its values one per line, `set` replaces the value, `append` adds values to a list setting, and `remove` (alias `rm`) resets a setting or drops matching list values.
Setting names complete in the shell, as do the values of boolean settings and the stored values of list settings when they are removed.

```bash
timber config show
timber config get auto_mise_trust
timber config set auto_mise_trust true
timber config append strip_github_owners nnutter acme
timber config remove strip_github_owners nnutter
timber config rm strip_github_owners
```

Automatic mise trust and automatic hk hook installation are disabled by default.
On the first eligible worktree creation in an interactive terminal, Timber offers to enable each feature.
The prompts default to No and save your answers, so Timber does not ask again.
After No, a prompt shows the matching `timber config set ...` command so you can enable the feature later.
Setting either setting records the choice explicitly, which also suppresses its prompt.
Non-interactive creation does not prompt or record a choice.

`strip_github_owners` lists the owners whose GitHub repositories register under the short name; `repo add` and `repo import` drop a listed owner from names they derive from GitHub remotes.

Enabling automatic trust permits mise configuration in eligible worktrees to execute code.
Eligibility requires a root-level, regular `mise.toml` and a GitHub upstream owned by you or one of your organizations.
Timber uses authenticated `gh` lookups and caches the identity for 24 hours in `$XDG_DATA_HOME/timber/github-identity.json` (fallback: `~/.local/share/timber/github-identity.json`).
Remove this cache after switching GitHub accounts or changing organization membership to force a fresh lookup.
If Timber cannot refresh an invalid cache, it warns and skips trust without failing worktree creation.
A failed `mise trust` also produces a warning and keeps the worktree.

Enabling automatic hk hook installation runs `hk install` in eligible worktrees.
Installed hooks run repository-defined commands on Git events.
Eligibility requires a root-level, regular `hk.pkl` and a GitHub upstream owned by you or one of your organizations.
Timber adds `--mise` when the worktree also has a root-level, regular `mise.toml`, so hooks can use mise-managed tools.
A failed `hk install` also produces a warning and keeps the worktree.

### Per-worktree Git hooks

Linked worktrees share one hooks directory by default.
`create` and `switch` give each worktree its own directory at `<git-dir>/hooks` so that hooks can differ per worktree.
Timber copies the hooks that the worktree had before the split, and `switch` adds the setting to a worktree that an older Timber version created.

Timber sets `core.hooksPath` only when no scope sets it already.
A hooks path from your Git configuration, from a hook manager such as hk, or from an earlier Timber run stays in control.
A failure to configure hooks in `switch` exits non-zero, so the shell does not change directory.

Per-worktree configuration needs the `extensions.worktreeConfig` Git extension.
Timber turns it on when it first configures hooks, and moves the bare repository marker into the main worktree configuration first, because Git stops special-casing `core.bare` once the extension is on.
Git versions older than 2.20 reject this extension.

Entry points:

- [internal/timber/config.go](internal/timber/config.go): settings and config command
- [internal/timber/github_identity.go](internal/timber/github_identity.go): identity cache
- [internal/timber/mise_trust.go](internal/timber/mise_trust.go): eligibility and trust
- [internal/timber/hk_install.go](internal/timber/hk_install.go): hk hook installation
- [internal/timber/worktree_hooks.go](internal/timber/worktree_hooks.go): per-worktree hook configuration

## Commit review

`timber review` embeds the Go implementation from [nnutter/git-review](https://github.com/nnutter/git-review).
It stores review state separately from the standalone tool.
History from the standalone tool and earlier Timber builds is not migrated.
Interactive review still requires `tuicr` on `PATH`.

```bash
timber review status --json
timber review log --oneline
timber review commits
timber review feedback --json
```

Run `timber review` by itself in a terminal to open a stack picker over the same stacks as `timber review status`.
The cursor starts on the first stack that still needs review.
Press enter to review the selected stack with tuicr, `r` to reload status, or `q` to quit.
After tuicr exits, Timber prints the review result and opens the picker again with refreshed status.
`timber review --json` without a subcommand is an error; use `timber review status --json` for machine-readable status.

A review covers the stack patch and the commit message that tuicr shows.
A rebase keeps a review because neither changes.
An `amend!` or `reword!` fixup, or applying one, changes the message and asks for a new review.

`timber review auto` delegates review of `Refactor:` stacks to an AI model.
An approval is recorded as model evidence and shows as `Auto-Approved`.
An abstention is recorded and shows as `Auto-Reviewed` until the stack content or message changes.
Each result is recorded as its stack completes, so a failed or interrupted run keeps finished work and the next run resumes with the stacks that have no result.

Configure the endpoint in `$XDG_CONFIG_HOME/timber/model.json`, a file that follows [Pi's models schema](https://pi.dev/schemas/models.schema.json):

```json
{
  "$schema": "https://pi.dev/schemas/models.schema.json",
  "providers": {
    "openai": {
      "baseUrl": "https://api.openai.com/v1",
      "api": "openai-responses",
      "apiKey": "$OPENAI_API_KEY",
      "models": [{ "id": "gpt-5.2", "maxTokens": 16384 }]
    }
  }
}
```

A model must use `api: "openai-responses"`.
`--model` or `TIMBER_REVIEW_MODEL` selects `provider/model` or an exact model ID; a file with one model needs no selection.
`apiKey` and `headers` values can be a literal, `$NAME`/`${NAME}` environment interpolation, or `!security ...` output, which keeps a secret out of the file.
Timber runs only `/usr/bin/security` with the remaining words as literal arguments and never uses a shell, so `!security find-generic-password -s my-service -w` reads one keychain item.
The flag beats the environment and the environment beats the file, so a missing file falls back to `OPENAI_API_KEY` and `OPENAI_BASE_URL`.
`--dry-run` assesses without recording results.

The generated shell wrapper also supports `t review …`, including nested command and flag completion.
Review commands operate on the current checkout, not a Timber worktree selector.
Run `timber review --help` for all commands and flags.

Install the review feedback skill with `timber review --install-skill`.
Use `--force` to replace an existing installation.
For the Pi extension and package installation, see [pi/README.md](pi/README.md).

## Version tags

`timber bump` fetches branches and tags from `origin`, creates the next semantic version tag on `origin/HEAD`, and pushes the tag to `origin`.

```bash
timber bump --patch
timber bump --patch @timber
timber bump --minor --pattern 'v1.*' @timber
timber bump --major --no-push @timber
timber bump --patch --release --no-open @timber
```

Exactly one of `--major`, `--minor`, or `--patch` is required.
The command reads the highest strict `vMAJOR.MINOR.PATCH` tag in the repository and creates an annotated tag.
It requires a configured `origin`, including with `--no-push`.

- `@<repo>` selects the repository from any directory, including outside a Git checkout.

- `<worktree>@<repo>` selects the repository through a named worktree.

- With no selector, the current worktree identifies the repository.

- `--pattern` limits candidates the way `git tag -l <pattern>` does.
  Tags that are not strict semver are skipped.
  A pattern that matches no tag is an error, so a typo cannot invent a fresh version; without a pattern, a repository without a usable tag starts at `v0.0.0`.

- `--no-push` leaves the new tag local.

- `--release` creates a draft GitHub release for the new tag with authenticated `gh` and prints its URL after the tag.
  The URL is opened with `open` or `xdg-open`; `--no-open` skips that.
  A missing or failing browser warns and still reports the bump as successful.

The new tag is on stdout, so `TAG=$(timber bump --patch @timber)` captures it.

Entry points:

- [internal/timber/bump/version.go](internal/timber/bump/version.go): parsing, ordering, and bumping of tags
- [internal/timber/bump_tag.go](internal/timber/bump_tag.go): tag creation, push, draft release, and browser steps
- [internal/cli/bump/bump.go](internal/cli/bump/bump.go): command flags and output

## Agent skills

Install the bundled general-purpose Timber skill for agents with:

```bash
timber --install-skill
# To update an existing installation explicitly:
timber --install-skill --force
```

This writes [skills/timber/SKILL.md](skills/timber/SKILL.md) to `~/.agents/skills/timber/SKILL.md`, using the same installation layout as `timber todo --install-skill` for the separate `timber-todo` checklist skill.
Existing skill files are preserved unless `--force` is given.
No repository registration or GitHub authentication is needed to install a skill.
Use a build containing this feature if an older binary does not recognize the flag.

The general skill covers repository discovery, explicitly qualified worktree creation, JSON status inspection, TODO lookup, and approval-gated cleanup.
It requires Timber and Git on the agent runner's `PATH`; GitHub PR status also requires authenticated `gh`.
It does not require the interactive zsh wrapper.
See the skill for configuration, side effects, and safety limitations.

Agents that discover `~/.agents/skills` can load the installed `timber` skill.
For agents with another skill directory, copy `skills/timber` into that agent's documented discovery location; the installer does not configure individual agents.
Restart or refresh the agent's skill catalog if it caches discovery.

## Development

This repository uses [mise](https://mise.jdx.dev) for tools and tasks.

```bash
mise install --locked
mise run setup
mise run validate
```

`mise run validate` runs checks and tests without applying fixes.
`mise run all` runs fixes, tests, and checks.
`mise run fix` applies every configured fixer, including `go fix` and `go mod tidy`.
`mise run test` runs the Go suite with coverage and the Pi extension's Node tests.
Zsh completion tests also need `zsh`, `python3`, and PTY support; `mise run ci-test` requires these dependencies rather than silently skipping those tests.
`mise run check` runs the configured checks, including gitleaks, and validates skills.
`mise run coverage` runs the tests and prints coverage.
`mise run demo` re-renders the [demo](#demo) GIF, MP4, and still from `docs/demo/demo.tape` (needs a working Chrome for VHS).
`mise run install` registers the hk Git hooks from `hk.pkl` without removing other hook managers.
`mise run setup` installs the Pi extension's type dependencies before running the `install` task.
The commit-message hook requires `timber` on `PATH`.

## Shell integration

Generate a zsh function that wraps the CLI (default name `t`):

```bash
timber generate zsh
# or: timber generate zsh --name t --out $XDG_DATA_HOME/zsh/site-functions --force
```

The default command generates the wrapper `t`, the completion `_t`, and the autoload helper `_t_autoload`.
The helper starts with `#autoload t`, which lets `compinit` make `t` available without `source` or an explicit `autoload` command.
With `--name foo`, the command generates `foo`, `_foo`, and `_foo_autoload`, and the helper starts with `#autoload foo`.
Ensure the output directory is on `fpath` before zsh runs `compinit`, then restart zsh or run `compinit`.

The generated function:

- routes most commands to `timber` (`t create`, `t list`, `t prune`, …)
- after a successful `t create`, `t stack add`, or `t stack init <name...>`, `cd`s into the new worktree unless `--no-cd` is given
- provides a shell-only `switch` that `cd`s into a worktree
- `t switch -c` or `t switch --create` creates the worktree first, then `cd`s, unless `--no-cd` is given
- `t switch <name>` uses that worktree if the name exists in exactly one registered repository
- `t switch <Tab>` completes worktree names from every registered repository
- Unique names complete without `@`
- If a name exists in more than one repository, completion offers `<name>@<repo>` for each one (`artisinal@liaison`, `artisinal@persona`)
- after a successful `t remove`, `t stack remove`, or `t stack prune` of the worktree the shell is in, or after a successful `t repo import`, `cd`s to `$HOME`

```bash
t repo add nnutter/timber
t create feature/login@timber   # then cd into it
t create feature/custom@timber ../checkout # custom location, then cd
t create @timber                # use the repository name if available, then cd into it
t switch feature/login@timber
t switch feature/login          # unique name across repositories
t switch -c feature/new@timber  # create then cd
t switch feature/new@timber -c  # same; -c can follow the name
t create --no-cd other@timber   # create only
t remove feature/login          # cd $HOME only if you are inside it
t list
t list @timber
```

## Commands

The following aliases are available for the commands below:

| Command | Alias |
| --- | --- |
| `list` | `ls` |
| `prune` | `clean` |
| `remove` | `rm` |
| `move` | `mv` |

The nested command groups have these aliases as well:

- `repo list` → `repo ls`
- `repo remove` → `repo rm`
- `repo rename` → `repo mv`
- `review approve` → `review confirm`
- `review reset` → `review clear`
- `stack prune` → `stack clean`
- `stack remove` → `stack rm`

Zsh completion expands an alias to the command it stands for: `t ls<tab>` becomes `t list` with a trailing space.
The expansion waits while a command name shares the typed prefix, so `t r<tab>` still lists `review`, `repo`, and `remove`.

### Custom command aliases

Define a command alias in your Timber config:

```bash
timber config alias.rs 'review status'
timber rs --json
t rs --json
timber config remove alias.rs
```

Timber splits the alias value on whitespace and appends the arguments you pass at invocation.
Built-in command names take precedence over configured aliases.
Regenerate the zsh wrapper with `timber generate zsh --force` so aliases for commands such as `switch` can change the shell's current directory.

### Repository selection

Worktree commands take an optional `<worktree>@<repo>` qualifier on the name argument.

- `feature/login@timber` selects that worktree in the `timber` repository
- `feature/login` is enough when the name exists in exactly one registered repository
- `@timber` selects the repository with no worktree name (`create` uses the repository name if available and picks a random name otherwise; `list` and `prune` pin that repository)

`list` and `prune` use every registered repository unless `@<repo>` pins one.

`create` (and `switch -c`) use the current repository when the cwd is a managed worktree of a registered repo, otherwise an interactive picker.
`remove`, `move`, and `pr create` with no name target the managed worktree that contains the cwd.
`bump` with no name targets the same worktree, and `bump @<repo>` targets the repository's default branch.

In non-interactive environments commands that need a single repository fail unless `@<repo>` is set or the cwd auto-detects a managed repo.

Worktree names must not contain `@`.

### Command summary

For full flags and examples, see `timber --help` and `timber <command> --help`.

| Command | What it does |
| --- | --- |
| `repo add` | Register a bare repository (GitHub `owner/repo` shorthand supported) |
| `repo init` | Create a local repository with an empty initial commit (`-b`/`--initial-branch`, default `main`) |
| `repo list` | List registered repositories with aliases and origin URLs (`--json` prints them as JSON) |
| `repo grep` | Search content at `origin/HEAD` across repositories, with `git grep` flags and pathspecs (`--repo`, `--fetch`) |
| `repo import` | Convert an existing clone into a managed repository |
| `repo fix` | Move bare repositories from the old data directory into the worktree root, repair worktree links, and set `push.default=current` |
| `repo remove` | Unregister a bare repository once its worktrees are gone |
| `repo rename` | Rename a repository and move its worktree directories |
| `config` | Show settings or change them with `show`, `get`, `set`, `append`, and `remove` (`rm`); keys and values complete in the shell |
| `create` | Create a worktree for a branch, optionally across repositories with repeatable `--repo` |
| `batch create` | Create same-name worktrees in two or more repositories |
| `foreach` | Run a command or start an agent in each worktree of a batch |
| `switch` | Shell-only: `cd` into a worktree, creating it first with `-c` |
| `list` | List worktrees with merge/dirtiness status, optional TODO and review progress (`--todo`, `--review`, or `--json`), and checkout paths (`--location` or `--locations-only`), or show one table per batch with `--batches` |
| `prune` | Remove clean, merged worktrees (`--dry-run`, `--prompt`) |
| `remove` | Remove worktrees and their branches, optionally across repositories with repeatable `--repo` (`--force` overrides safety checks) |
| `move` | Move a worktree checkout to a new path (`name[@repo] <path>`) |
| `pr create` | Push a fast-forwardable worktree branch if needed and open a GitHub pull request (`--title`, `--body`, `--base`, `--draft`, `--auto-merge`, `--merge-method`) |
| `stack init` | Initialize a `gh stack` from the current worktree or create/adopt stacked worktrees (`--base`) |
| `stack add` | Create a stacked worktree on top of the current worktree and register it with `gh stack` |
| `stack rebase` | Cascade `git rebase` across the worktrees of the active stack (`--upstack`, `--downstack`, `--no-trunk`, `--continue`, `--abort`) |
| `stack prune` | Remove merged worktrees from the active stack, dissolving local tracking when all layers are merged or repairing remaining layers (`-f`/`--force`, `-n`/`--dry-run`) |
| `stack remove` | Remove a worktree from the active stack, rebase and re-parent upper layers, and repair `gh stack` tracking (`-f`/`--force`) |
| `stack push` | Push the active stack's branches with `gh stack push` (`--remote`, `--no-atomic`) |
| `stack submit` | Publish the active stack as GitHub pull requests with `gh stack submit` (`--auto`, `--open`, `--draft`, `--remote`, `--no-atomic`) |
| `stack view` | Show the active stack from `gh stack view --json` as a table |
| `status` | Show Git, review, and pull request status alongside worktree and repository TODO progress |
| `check` | Validate commit messages and fixup order in a Git revision range (`@{upstream}..HEAD` by default) |
| `bump` | Create and push the next semantic version tag (`--major`/`--minor`/`--patch`, `--pattern`, `--no-push`, `--release`, `--no-open`) |
| `hooks commit-msg` | Add a Gerrit-compatible `Change-Id` to a commit message (`timber review commit-msg` stays as a hidden alias) |
| `todo` | Open the repository's `TODO.md` in `$EDITOR` (`@<repo>` selects a registered repository, `--worktree` opens the worktree list, `--both` opens both lists) |
| `todo prune` | Remove completed TODO items; items with open children stay and are reported (`--worktree`, `--both`, `-n`/`--dry-run`) |
| `quotas` | Show AI subscription usage, soonest waste first (`--tui` refreshes every 5 minutes, keys 1/5/0 choose 1/5/10, `--warm` starts unused 5-hour windows in `--tui`, `--json` prints the report, `--rolling` includes OpenCode Go's 5-hour window) |
| `generate zsh` | Generate the `t` wrapper, completion, and autoload helper |

### Work across repositories

A batch consists of worktrees with the same name in at least two registered repositories.
Create them together with `batch create` or `create --repo`, or create them one at a time using the same name.

```bash
timber batch create tool-updates@backend --repo frontend
timber list --batches
timber foreach tool-updates
timber foreach tool-updates -- git rev-parse HEAD
timber foreach tool-updates --codex 'Run mise run upgrade and review the diff.'
timber remove tool-updates@backend --repo frontend
```

`create` and `remove` combine the `@repo` qualifier with each `--repo` flag.
They report the result for each repository and warn when the worktree is already in the requested state.
`list --batches @backend` shows all members of batches that include `backend`.

`foreach` uses one Rex session, Herdr TUI workspace, or Herdr Desktop space per batch and one tab per worktree, with the agent on the left and the command pane on the right.
The command pane returns to its interactive shell after each command, with the output still available.
Dashboard commands are entered at the pane's interactive shell prompt.
Zsh panes report command completion and errors.
Older panes report when the command has been sent.
Pass repeatable `--repo` flags to `foreach` to create or reuse worktrees in those repositories before launching the jobs.
Timber selects the first available orchestrator on `PATH`, checking Rex before Herdr.
Use `--orchestrator rex` or `--orchestrator herdr` to select one explicitly.
Use `timber foreach tool-updates --orchestrator herdr` from Herdr Desktop or a running Herdr TUI session.
Desktop requires `herdr-app` and `herdr-core` (or `hc`) on `PATH`.
The agent flags are `--antigravity`, `--claude`, `--codex`, `--grok`, `--muse`, and `--pi`.
Commands and agent prompts run in parallel across worktrees, throttled to 4 active per lane by default (`--jobs` / `-j`; pass `0` for unlimited).
Agent throttling tracks OSC 7501 program status (and Herdr agent status), releasing a slot when an agent becomes `idle`, `done`, `blocked`, `error`, or exits.
Run `foreach <name>` in a terminal to open the dashboard before submitting any jobs.
The dashboard sends plain input to the agents and submits input starting with `!` to the worktrees' interactive shells.
Choose an agent on the first prompt if the batch has no active agent and no agent flag was passed.
Type to filter agents, use the arrow keys to move, and press Enter to send the prompt.
Follow-up prompts go to the live conversations, and a prompt starts a new conversation in the same pane after an agent exits.
When upgrading a Rex batch with separate sessions, the dashboard can adopt the live agent session and leaves the older command session available for its output.
The composer starts in Insert mode.
Press Enter to submit, Alt+Enter to insert a newline, or Escape to enter Normal mode.
Normal mode supports `h/j/k/l`, `w/b/e`, `0/$`, `gg/G`, and `x`.
Press `i` or `a` to return to Insert mode.
Press Tab to switch to the worktree list, Space to toggle the highlighted worktree, `a` to enable all, or `x` to disable all.
All worktrees start enabled, and each submission goes to the worktrees enabled at the time.
Press `q` in Normal mode or in the worktree list to close the dashboard.
Ctrl+C interrupts running jobs.
Press `t` in the worktree list to send SIGTERM to jobs that Timber launched directly.

### Search repositories

`repo grep` searches the fetched `origin/HEAD` of every registered repository, or of the repositories named by repeatable `--repo` flags.
Patterns, pathspecs, and common `git grep` flags apply; each result is prefixed with the repository name.

```bash
timber repo grep 'func main'
timber repo grep -n 'TODO' --repo timber -- '*.go'
timber repo grep -i -e 'session' -e 'cookie' -- 'internal/*.go'
timber repo grep 'TODO' --fetch
```

Each match is `repo:path:text`, or `repo:path:line:text` with `-n`.
`-l` prints `repo:path` for each file with a match.
`--which` prints the name of each repository with a match, once.
`--fetch` updates `origin/HEAD` first; without it, the stored refs are searched.
A repository without `origin/HEAD` is skipped with a warning when every repository is searched, and fails when named with `--repo`.
No matches exits successfully.

## Typical Flow

```bash
# once: install wrapper
timber generate zsh

# register a repo
t repo add nnutter/timber

# day to day
t create feature/login@timber
t switch feature/login@timber
# ... work ...
t switch main@timber   # if you created a main worktree
t prune @timber
# or:
t remove feature/login
```
