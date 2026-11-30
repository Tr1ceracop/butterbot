# butterbot

![butterbot](docs/mascot.png)

A terminal front end for coding agents.

butterbot runs Claude Code (`claude -p` over stream-json) in a directory and
shows the chat, every tool call, a diff per turn and the whole branch, and lets
you comment on diff lines; the comments go back to the agent.

## Install

```bash
nix run git+https://git.tr1ceracop.de/gitea_admin/butterbot
nix profile install git+https://git.tr1ceracop.de/gitea_admin/butterbot
```

The flake also has `overlays.default` (adds `pkgs.butterbot`). butterbot needs
`git` and the agent (`claude`) on `PATH`.

## Versions and releases

`develop` holds ongoing work; `main` holds releases, tagged `vX.Y.Z`. The
version lives in `VERSION` (one line, no `v`): the last release, `0.0.0` before
the first one. Only a release commit changes it.

`butterbot --version` prints the version, commit, date and Go version. `nix
build` uses `v` + `VERSION` and passes the commit in, as flakes cannot see tags;
builds after a release show that release plus their own commit. `go build`/`go install` fall
back to the version Go stamps from git.

Pushing a tag runs `.forgejo/workflows/release.yml`: it fails unless the tag is
`v` + `VERSION`, then runs the tests, builds linux
binaries (amd64, arm64) with the tag baked in, and publishes a Forgejo release
with the commits since the previous tag as changelog.

To release `X.Y.Z`:

1. On `develop`, set `VERSION` to `X.Y.Z` and commit `release: vX.Y.Z`.
2. Merge `develop` into `main` (merge commit), tag `vX.Y.Z` on `main`, push
   `main` and the tag.
3. Merge `main` back into `develop` (fast-forwards if `develop` did not move),
   so the tag is reachable for `git describe`.

Hotfixes branch from `main`, set `VERSION` to the patch release, merge into `main`, get tagged, and `main` is merged
into `develop` (no cherry-picks).

## Usage

```
butterbot [--dir DIR] [--state DIR] [-s [ID] | -c] [--yolo] [--agent-type claude] [-- claude args…]
butterbot [flags] --agent -- agent command…
butterbot ask [--dir DIR] [--read-only | --yolo] [--cost default|cheap] [PROMPT] [-- agent args…]
butterbot completion bash|zsh|fish
```

| Flag | Does |
|------|------|
| `--dir DIR` | workspace root (default: see below) |
| `--state DIR` | keep sessions and snapshots in DIR instead of `<root>/.butterbot` |
| `-s`, `--session ID` | resume the session ID, or the only one whose ID starts with it; alone, start with the session list (`:sessions`) |
| `-c`, `--continue` | resume the most recently used session no other butterbot has open |
| `--yolo` | skip permission prompts (`--dangerously-skip-permissions`) |
| `--agent-type TYPE` | the agent: `claude` (Claude Code, default; the only one so far) |
| `--agent` | the arguments after `--` are the agent command, run instead of `claude` |

Without `--agent`, arguments after `--` are appended to claude's command line
(`butterbot -- --model haiku`). With `--agent` they replace `claude`, e.g. a
wrapper that runs it in a container:

```bash
butterbot --state /tmp/bb --agent -- podman exec -i -w "$PWD" sandbox claude
```

butterbot appends its own flags to the agent command (`-p`, stream-json in and
out, `--permission-prompt-tool stdio` or `--dangerously-skip-permissions`,
`--append-system-prompt`, `--resume`), then the claude args. It needs a terminal.

`butterbot completion bash|zsh|fish` prints a completion script; `-s <tab>`
cycles through the workspace's sessions, newest first, described by when they
were used, their turns and first message. The nix package installs the
scripts; elsewhere, e.g. `source <(butterbot completion zsh)` in `~/.zshrc`.

### One-shot: `butterbot ask`

`butterbot ask` sends one prompt (the argument, else stdin) to the agent in
`--dir` (default: the working directory), prints its final reply to stdout and
exits; no TUI, no session saved, no terminal needed. Nobody answers permission
prompts, so each one is denied unless `--yolo`. Scripts call it the same way,
whichever agent `--agent-type` picks:

| Flag | Does |
|------|------|
| `--read-only` | only tools that read the directory (claude: `--tools Read,Grep,Glob --strict-mcp-config`) |
| `--cost cheap` | a cheap model (claude: `--model haiku`); args after `--` still override it |

`--agent-type`, `--agent` and `--agent-kill` work as for the chat.

```bash
butterbot ask --read-only --cost cheap "What does this repo do?"
```

## How it works

- **Workspace.** The root is `--dir`, else the nearest directory from the
  working directory up that holds a `.butterbot/` (the search stops at `$HOME`),
  else the git top level, else the working directory. The agent always runs in
  the root, as Claude keys sessions by working directory. The workspace's repos
  are the root if it is a git repo, else the git repos directly below it: start
  once in the parent of several repos, and later runs find it from any of them.
- **State.** `.butterbot/` (or `--state`) holds
  `sessions/<workspace>/<session>.jsonl` plus a `.lock` and
  `snapshots/<repo>.git`, where `<workspace>` is a hash of the root, so several
  workspaces can share one `--state`. It contains a `.gitignore` of `*`, so it
  never shows in `git status`.
- **Sessions.** Claude owns them. Each run starts a new session; `-s ID`,
  `-c` or `:session ID` resumes one, which no other butterbot may hold (`flock`
  on `<session>.lock`). The
  session log keeps what Claude's transcript does not: tool output (up to
  64 KB per call), turn records with snapshots and stats, review comments,
  permission answers. A resumed session renders its history from it.
- **Snapshots.** At the start of each turn and around each tool call that may
  change files (not reads, searches or fetches), every repo is committed into
  `snapshots/<repo>.git`, a bare repo with alternates to the repo's own
  objects, through a private index (`add --all`, `write-tree`,
  `commit-tree -p HEAD`, ref `refs/butterbot/<workspace>/<commit>`). An
  unchanged worktree gives the previous commit, so nothing new is stored. The
  repo's index and branch stay untouched, and changes made by shell commands
  are caught.
- **Diffs.** The branch view diffs the merge base with the default branch
  (`origin/HEAD`, else `main`, else `master`) against the worktree now. A turn
  runs from its start to the next turn's start, the latest turn to the
  worktree now; a tool call from its start to its end. An agent's view replays
  only its own tool calls' changes (`git merge-tree`), leaving out what others
  changed in between. Calls that ran at the same time as others are marked:
  their diffs may contain the others' changes. Views ending now refresh after
  each tool call and every 5s; their snapshots are kept only when commented
  on. For display, git's coloured diff goes through your
  `interactive.diffFilter` (e.g. `delta --color-only`), as `git add -p` does.
- **Agents.** butterbot talks to the agent through a port; an adapter per
  agent type builds its command line, reads its output and maps its tool
  names to kinds (read, edit, write, command, search, fetch, web search,
  subagent, MCP, other), which the chat and panes show. Claude Code is the
  only adapter.
- **Review comments** go to the agent as `<review_comment>` blocks with the
  file, line range, turn and diff lines; their format is explained once in the
  system prompt.

## Screen

```
api · feat/login · sonnet-4-5                                                turn 3 · idle
› fix the login redirect                  │[Tools]  Changes ──────────────────────────────────
                                          │turn 3
⚙ Read 2 files, edited 1, ran 1 cmd  ◂    │  ✓ Read   auth/login.go
The redirect lost the original path. …    │  ✓ Edit   auth/login.go                    +10 −3
── turn 3 · 8.2s · 2 files +12 −4 ──      │  ✓ Bash   go test ./auth/...                 1.2s
                                          │───────────────────────────────────────────────────
                                          │✓ Bash · done · 1.2s
› _                                       │$ go test ./auth/...
j/k select · enter full screen · y copy · pgup/pgdown detail · tab changes · shift+tab input · esc close
```

- **Header:** workspace · branch · model, and the agent shown if not the main
  one; right: subagents running, turn and state (idle, waiting for
  permission, stopped).
- **Chat:** your messages (`›`), the agent's replies (Markdown once complete),
  review comments as cards, warnings (`!`), while a turn runs a line saying
  whether the agent is thinking or working, and a permission box above the
  input (Bash command, Edit/Write as a diff; `y`/`n`).
- **Tool groups:** consecutive tool calls form one `⚙` line. Marks: `✗` failed,
  `⊘` denied, `■` interrupted. A subagent's own calls stay out of the chat.
- **Agents:** while there are subagents, the right pane has an **Agents** tab
  (`:agents` opens it). It lists the main agent and the active subagents (and
  the one shown), nested under the one that started it, with status, run time
  and calls. The highlight is the agent shown: moving it switches agents;
  `enter` or `esc` closes the pane on that agent. `a` toggles between active
  and all agents; `x` removes an inactive agent from the list until it runs
  again.
  `:agent <name>` opens one directly (`:agent main` goes back). An agent's
  view shows its replies, calls and report in the chat, its calls in Tools,
  and in Changes its own changes from the snapshots of its calls, marked when
  they overlap with other agents' calls (sessions logged without call
  snapshots fall back to its edits, located in the file, and its commands).
  A subagent in a worktree of its own (Claude Code's `isolation: "worktree"`)
  shows its branch in the header, and in Changes the worktree from where it
  left the repo, commits and uncommitted changes alike; the workspace's diffs
  leave the worktree out. Comments on it name the worktree.
  A subagent's view is read-only: it has no input, since Claude Code's
  `-p` mode cannot message a subagent directly. Review comments go to the
  main agent; a comment on a subagent's edit names the subagent and its
  agent ID, so the main agent can pass it on.
- **Usage:** the header shows the shown agent's context, e.g. `12% 24k/200k`
  (green below 20%, yellow to 50%, red above; only the tokens until the
  first turn ends, as Claude Code reports the window size with it);
  the Agents tab lists every agent's.
  `:usage` shows each agent's context, the session's turns, cost and
  duration, and the five-hour and seven-day rate limits.
- **Right pane:** hidden by default. **Tools** lists every call by turn, with the
  selected call's detail below (command and output, edits as diffs, a
  subagent's calls and report). **Changes** lists changed files by repo with the
  selected file's diff below, for the branch (default), one turn
  (`turn 3 of 5`, `(live)` for the latest), one tool call, or one agent.
  **Agents** (only with subagents) lists the agents, see above.

To review: `:changes`, move into the diff, `v` to start a selection, `j`/`k`
to extend it, `c` to comment (the editor opens in insert mode), `esc` then
`enter` sends it; commented lines get `●`.

## Modes

butterbot starts in **normal** mode, like vim. The status bar shows the mode.

- **Normal:** `enter` sends the input. `i` `a` `I` `A` `o` `O` start
  inserting; `h` `l` `w` `b` `0` `$` move; `x` `dd` `D` delete; `gg` `G` go to
  the first / last line. `j`/`k` move through the input; `k` on its first line
  scrolls the chat up (**scroll**), and `j` at the chat's end goes back into
  the input.
- **Insert:** typing goes to the input; `enter` is a newline; `esc` returns to
  normal mode.
- **Command:** `:` opens a command line below the header. `tab` / `shift+tab`
  cycle through completions, shown grey as you type; `enter` runs the command,
  `esc` drops it.

| Command | |
|---------|---|
| `:agents` | open the pane on Agents |
| `:agent <name>` | show an agent's view; `main` for the main agent |
| `:tooluse` / `:changes` | open the pane on Tools / Changes |
| `:usage` | context size per agent, session totals, rate limits |
| `:models` / `:model` | list the agent's models to switch to one |
| `:model <name>` | switch the model by ID or name, matched loosely (`opus 5.5`) |
| `:sessions` / `:session` | list the workspace's sessions to switch to one, or to a new session |
| `:session <id>` / `:session new` | switch to a session by ID or ID prefix, or to a new one; asks first while a turn or background tasks run |
| `:mcps` | the agent's MCP servers: state, scope, tools (`enter`); `a` signs in (OAuth), `c` reconnects, `r` refreshes |
| `:mcps reload` | reconnect every MCP server, reading its configuration anew; servers added to the configuration need a new session |
| `:mouse on` / `:mouse off` | mouse mode |
| `:q` / `:quit` | quit; asks first while a turn or background tasks run |

## Keys

| Key | Input focused (normal mode) | Pane focused |
|-----|---------------|--------------|
| `enter` | send | Tools: detail full screen, or open a subagent's view; Changes: into the diff; Agents: close the pane |
| `esc` | — (insert mode: back to normal) | one step back, then close the pane |
| `ctrl+c` | interrupt the turn and background tasks; else clear the input | same |
| `tab` | focus the pane, if open | next tab |
| `shift+tab` | — | focus the input (the pane stays open) |
| `pgup` / `pgdown` | scroll the chat | scroll the detail / diff |
| `ctrl+home` / `ctrl+end` | chat top / newest | — |
| `y` / `n` | answer a permission prompt | — |

Tools tab: `j`/`k` select a call, `l`/`h` expand / collapse a subagent, `y`
copies a Bash command (OSC 52), `d` shows the call's changes, `f` lists only
calls that changed files, `s` mixes in subagents' calls (coloured, labelled
with the agent).

Agents tab: `j`/`k`, `g`/`G` switch to another agent, `a` all / active
agents, `x` remove an inactive agent, `enter`/`esc` close the pane.

Changes tab:

| Key | File list | Diff |
|-----|-----------|------|
| `j` / `k` | select a file | move the cursor; extend a selection |
| `enter` / `l` | into the diff | — |
| `h` / `esc` | — | back to the files |
| `g` / `G` | — | top / bottom |
| `t` | cycle branch / turn / tool call / agent | same |
| `[` / `]` | earlier / later turn, tool call or agent | same |
| `r` | reload | same |
| `v` / `c` | — | start a selection / comment |
| `D` / `S` | full host view / side by side | same |

`D` suspends the TUI and runs `git diff` on the snapshots with your pager; `S`
does the same side by side (delta only).

Mouse mode is on by default: clicks on a `⚙` or turn line open the pane there,
clicks in the pane select tabs, calls, files, lines and agents, a click on a subagent's header leads back, and the wheel
scrolls. `:mouse off` turns it off, so the terminal's text selection works.
