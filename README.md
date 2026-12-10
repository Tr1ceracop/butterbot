# butterbot

![butterbot](docs/mascot.png)

A terminal front end for coding agents.

butterbot runs Claude Code (`claude -p` over stream-json) in a directory and
shows the chat, every tool call and a diff per turn, and lets you comment on
diff lines; the comments go back to the agent. A review page shows the
checked-out branch: its commits since it left its target, all their changes
and each commit's own, and, when the branch has an open merge request on
Forgejo or GitLab, its title, description and review threads.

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
butterbot review [--dir DIR] [--state DIR] [--yolo] [REPO] [-- claude args…]
butterbot forges [--dir DIR] [--state DIR] [--yolo] [-- claude args…]
butterbot ask [--dir DIR] [--read-only | --yolo] [--cost default|cheap] [PROMPT] [-- agent args…]
butterbot completion bash|zsh|fish
```

| Flag | Does |
|------|------|
| `--dir DIR` | workspace root (default: see below) |
| `--state DIR` | keep sessions and snapshots in DIR instead of `<root>/.butterbot` |
| `-s`, `--session ID` | resume the session ID, or the only one whose ID starts with it; alone, start with the session list (`:sessions`) |
| `-c`, `--continue` | resume the most recently used session that began in the agent's directory and no other butterbot has open |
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
were used, their turns and first message; `review <tab>` through the
workspace's repos. The nix package installs the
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

### Merge requests: `forges.json`

The review page finds the open merge requests of the checked-out commit on
the forges listed in `$XDG_CONFIG_HOME/butterbot/forges.json`
(`~/.config/butterbot/forges.json`):

```json
{"forges": [
  {"host": "git.example.org", "type": "forgejo", "token_command": "pass show forgejo"},
  {"host": "work-gitlab", "type": "gitlab", "url": "https://gitlab.example.com", "token": "glpat-…"}
]}
```

| Field | Means |
|-------|-------|
| `host` | the host as the git remote URL names it: `git@host:owner/repo`, `ssh://git@host:222/…` (no port), `https://host:8443/…` (with port); an ssh alias works |
| `type` | `forgejo` (also Gitea) or `gitlab`; required |
| `url` | where the forge serves its web UI and API; default `https://<host>` |
| `token` | the access token |
| `token_command` | prints the token instead (run with `sh -c`, output trimmed) when the host is first needed, once per run, again only after it failed |

Without `token` and `token_command`, a Forgejo entry takes `FORGEJO_TOKEN`,
else `FORGEJO_ACCESS_TOKEN`, a GitLab entry `GITLAB_TOKEN`. The remote is the
one the branch tracks, else `origin` (always on a detached HEAD).

A merge request is HEAD's when it is open and

- its head is HEAD: a remote-tracking branch of the remote points at HEAD,
  or the forge reports HEAD as its head;
- its head is ahead of HEAD: a remote-tracking branch contains HEAD (only
  what was already fetched), unless the merge request's target, or the
  remote's default branch, already has HEAD;
- or its source is the checked-out branch, as before.

Forgejo pages through the repo's open pull requests (`GET
/repos/:owner/:repo/pulls?state=open`) and keeps those from one of these
branches or with HEAD as `head.sha`; for a fork with none, those of its
parent from the fork. GitLab asks `GET /projects/:id/merge_requests?state=opened&source_branch=…`
per branch and `GET /projects/:id/repository/commits/:sha/merge_requests`
for HEAD, keeping the open ones whose head is HEAD (a commit GitLab lacks is
none).

butterbot only reads git: it never fetches, checks out, resets or writes
refs or config in the reviewed repo. Bringing the checkout up to date is the
job of whoever made it.

A token is only ever sent to the `url` of its own entry. A host not listed is
no forge: butterbot sends it no request at all, so there is no guessing,
probing or default token. Without the file, or with an invalid one, the review
page works as before and says in its header why it has no merge request
features. butterbot reads the file anew whenever it changed, so a forge added
while a review is open counts on its next lookup (`r`).

### Editing and testing forges: `:forges`

`:forges` (or `butterbot forges`, which starts on it) lists the entries of
`forges.json` with host, type, where the token comes from (`env FORGEJO_TOKEN`,
`command`, `token`, or `none` when no variable is set) and the result of the
last test. The header names the file. An invalid file is shown with its error
and read-only: nothing overwrites it until it is fixed by hand (`r` reloads).

| Key | Does |
|-----|------|
| `a` | add a forge; the host of the first workspace repo whose remote is not listed is filled in, and the type when the host name tells it (`gitlab…`, `codeberg`, `gitea`, `forgejo`); no request is sent to find out |
| `e` / `enter` | edit the selected forge |
| `x` | delete it, after `y` |
| `t` | test every token at once |
| `r` | read the file anew |
| `esc` | back to the chat, or to the review page `:forges` was opened from |

In the form, `tab`/`shift+tab` move between host, type, url, token source and
its value; `space` (or `←`/`→`) toggles type and token source (environment,
command, plain token); `enter` saves, `esc` cancels. A plain token is masked
and may be pasted; the file is then written readable by you only (mode 0600). A
command such as `glab config get token --host gitlab.example.com` keeps the
token out of the file. Saving checks the entries as the file is checked on
reading, writes a new file next to the old one and renames it over it (a
symlinked file is written where it points), and keeps the other entries, their
order and fields.

`t` sends each token only to its own forge, and checks a repo only when the
workspace has one on that host:

- **GitLab:** `GET /api/v4/personal_access_tokens/self` for the token's
  scopes and expiry: `api` may post reviews, `read_api` only reads. With a repo,
  `GET /api/v4/projects/:id` for your role, the higher of project and group
  membership: Reporter may comment, approving may need Developer.
- **Forgejo:** with a repo, `GET /api/v1/repos/:owner/:repo` for your rights,
  then `POST /api/v1/repos/:owner/:repo/pulls/0/reviews` with an empty
  comment. Pull request 0 never exists, so this writes nothing: Forgejo checks
  the token's scope before it looks, answering 403 without
  `write:repository`, else 404. Without a repo, `GET /api/v1/repos/search?limit=1`
  only tells whether the token is valid.

Results read e.g. `✓ can post reviews on mobile/x/y (Maintainer, api, expires
2026-12-31)`, `⚠ read only: token lacks api scope`, `✗ token rejected`, `✗ no
token (set GITLAB_TOKEN or a token source)`. A token that expires within 14
days is a warning.

## How it works

- **Workspace.** The root is `--dir`, else the nearest directory from the
  working directory up that holds a `.butterbot/` (the search stops at `$HOME`),
  else the git top level, else the working directory. The agent runs in the
  git top level of the working directory when that is inside the root, else in
  the working directory; with `--dir`, in the root. The header names that
  directory when it is not the root. The workspace's repos
  are the root if it is a git repo, else the git repos directly below it: start
  once in the parent of several repos, and later runs find it from any of them.
- **State.** `.butterbot/` (or `--state`) holds
  `sessions/<workspace>/<session>.jsonl` plus a `.lock` and
  `snapshots/<repo>.git`, where `<workspace>` is a hash of the root, so
  several workspaces can share one `--state`. It contains a `.gitignore` of `*`, so it
  never shows in `git status`.
- **Sessions.** Claude owns them. Each run starts a new session; `-s ID`,
  `-c` or `:session ID` resumes one, which no other butterbot may hold (`flock`
  on `<session>.lock`). Any session of the workspace can be resumed from any of
  its directories, and then runs where the agent runs now; butterbot warns, as
  its MCP servers and settings may differ. `:sessions` shows each session's
  directory and lists the ones that began here first, then the others. The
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
- **Diffs.** A turn runs from its start to the next turn's start, the latest turn to the
  worktree now; a tool call from its start to its end. An agent's view replays
  only its own tool calls' changes (`git merge-tree`), leaving out what others
  changed in between. Calls that ran at the same time as others are marked:
  their diffs may contain the others' changes. Views ending now refresh after
  each tool call and every 5s; their snapshots are kept only when commented
  on. For display, git's coloured diff goes through your
  `interactive.diffFilter` (e.g. `delta --color-only`), as `git add -p` does.
- **Review.** The review page compares HEAD with its target: the merge
  request's target branch (`origin/<target>`) when it has one, else the
  upstream when that is another branch, else the default branch
  (`origin/HEAD`, else `main`, else `master`); on a detached HEAD without a
  merge request always the default branch. All changes run from the merge base to HEAD, a
  commit from its first parent to itself; only commits count, not the
  worktree. The diffs go through the snapshot repo, which borrows the repo's
  objects, coloured like the other diffs.
- **Agents.** butterbot talks to the agent through a port; an adapter per
  agent type builds its command line, reads its output and maps its tool
  names to kinds (read, edit, write, command, search, fetch, web search,
  subagent, MCP, other), which the chat and panes show. Claude Code is the
  only adapter.
- **Review comments** go to the agent as `<review_comment>` blocks with the
  file, line range, turn and diff lines, or from the review page the commit
  (`commit="<sha>"`) or range (`range="<base>..<head>"`) instead of the turn;
  their format is explained once in the system prompt. Nothing keeps the agent
  from editing during a review: the permission prompts guard edits.
- **Review threads:** each comment opens a thread with the agent. butterbot
  hosts an MCP server, `butterbot`, inside the stream-json pipe (an SDK
  server: no socket or process), whose tools the agent answers in:
  `reply_to_comment(id, body)`, `annotate(repo, path, lines, note)` to open a
  thread on lines itself (`a1`, `a2`, …), and `resolve(id)`. Your replies go
  to the agent as `<review_reply thread="…">` blocks. When a turn leaves a
  comment unanswered in its thread, the turn's last chat reply goes there
  (`from the chat`). Threads are kept in the session's log. A read-only agent
  (`butterbot ask`) gets no such server.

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
  review comments and the thread messages as one line each (`● c3
  api/x.go:12-15 · …`, `↳ agent → c3 …`, `◆ agent opened a1 …`, `✓ agent
  resolved c3`; a click opens the thread, see below), `path:line` citations
  in replies underlined (a click shows the line in Changes: the latest turn,
  else all of the agent's changes), warnings (`!`), while a turn runs a line saying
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
  selected file's diff below, for one turn (`turn 3 of 5`, `(live)` for the
  latest, the default), one tool call, or one agent.
  **Agents** (only with subagents) lists the agents, see above.
- **Review page:** `:review` (or `butterbot review`) covers the screen with
  the review of a repo's checked-out branch; a workspace of several repos
  lists them first, `:review <repo>` goes straight to one. The header names
  repo, branch (`detached at abc1234` on a detached HEAD) → target, base and
  head and the commit count, and below the merge request (`#12`, `!12` on
  GitLab), its title, author, state (open, draft), source → target and
  thread count, or why there is none (`no open MR`, `no open MR at abc1234`
  on a detached HEAD, `<host> not in forges.json`, `no token for <host>`,
  `token for <host> rejected`; the last three point to `:forges`).
- **Tabs:** below the header, `1` shows the **Overview**, `2` the
  **Changes**; the tab bar counts comments and drafts, files and threads.
  The page opens on Overview with a merge request, else on Changes.
- **Overview:** a list next to the selected entry's detail, like the
  Changes tab's sidebar and diff. Above them stay the warnings (HEAD is not
  the MR's head, new drafts blocked, threads, drafts or general comments
  loading or failed). The list has one line per entry, cut to its width:
  first the merge request's headline (`▤ #12 Add x`), then the comments on
  files (threads, your drafts, outdated threads; by file, side, new before
  old, and line), then the **general comments**, those on no line: GitLab's
  discussions not on the diff (without system notes such as `added 1
  commit`), Forgejo's comments of the pull request's conversation and the
  bodies of its published reviews, oldest first. A line shows a badge
  (`✎` draft, `outdated`, `✓` resolved, `✓ approved`, `✗ requested
  changes`), the author, the body's first line, the number of replies
  (`(+2)`) and of your draft replies (`✎+1`), and at its end, dimmed, the location (`x.go:L12–15`, `x.go:old
  L3`, `general`). When room is short the body is cut first, then the path
  from its left (`…/domain/x.go:L12–15`); the lines always show.
  The detail shows:
  - the headline: number and title, author · state · source → target, web
    URL, then the description as markdown;
  - a comment on a file: path and lines, an excerpt of All changes with 5
    lines around the commented ones (coloured like Changes, the commented
    lines marked `▐`, each hunk under its header, a `┄` rule between hunks;
    `loading diff…` until All changes is there), then the whole thread or
    the draft. Each comment is in a rounded frame like the prompt's, with
    author, time and badges (`outdated`, `✓ resolved`) in its top border,
    replies in their own frames indented below, your draft replies last
    (`✎ draft reply`); a draft's frame (`✎ draft`) is in the warning colour. A comment whose lines are no longer in the diff shows the hunk
    the forge stored with it, labelled `old state` (Forgejo), or `lines no
    longer in the diff` (GitLab, which stores none);
  - a general comment: its frames, the verdict and `✓ resolved` in the
    first one's border, then your draft replies.

  `j`/`k`/`g`/`G` select, `tab` (or `l`) moves the focus into the detail,
  where `j`/`k`/`g`/`G` scroll it, and `tab`/`h`/`esc` back; `ctrl+d`/`ctrl+u`
  and `pgdown`/`pgup` scroll the detail, as does the mouse
  wheel over it (over the list it selects). `enter` on a line comment goes
  to Changes, on All changes, with the cursor on the comment's (last) line;
  an outdated one lands on the nearest line of its side (`outdated: lines
  may have moved`), one on a file the diff lacks stays (`<path> is not in
  the diff any more`). `e` opens a line comment's file in `$EDITOR` at its
  line (an old-side line at the nearest new-side line of All changes). `E`
  and `X` edit and delete a draft right there, the editor below it in the
  detail; on a thread or general comment they work on its latest draft
  reply. `R` writes a reply, `z` resolves or unresolves (see below). Below 100 columns the list fills the page
  and the focused detail covers it. Without a merge request the first entry
  is the branch (`▤ feat/x → origin/main`), its detail says why there is no
  merge request and lists the commits.
- **Several merge requests:** when more than one is HEAD's, a picker lists
  them: number, title, source → target, author and how HEAD relates to it
  (`at HEAD`, `3 commits ahead`, `diverged`, `not fetched`), those at HEAD
  first. `enter` attaches one, with its target, threads and drafts; `esc`
  reviews without merge request features (`2 open MRs for HEAD: M chooses
  one`). `M` opens the picker again to switch; `r` keeps the one chosen and
  the tab shown.
- **Changes:** the sidebar has `All changes`, each commit and the files of
  the shown range (`◆2`: two threads); outdated threads and drafts are listed
  on the Overview. Threads show under the line they are on, in both layouts
  (side by side in the column of their side), each comment framed as on the
  Overview; resolved ones as one line, followed by your draft replies to
  them. All changes
  shows every current thread; a commit only those made with it as the merge
  request's head, on its new side, since only there its line numbers match.
  The cursor and selection skip thread lines. The diff
  shows unified or, with `s`, side by side (removed lines left, added lines
  right, paired per hunk, coloured by your diff filter). `v` selects lines,
  `c` asks the agent about them as in Changes; the comment names the commit
  or the range shown, and its lines keep their marker (`●`, `▐` over
  several) across commits and layouts; the cursor's line has the header's
  background. With the cursor on one of its lines, the comment's thread
  with the agent shows under its last line like a merge request's thread (`you · queued`
  until the agent takes it, then `you · c3`, `waiting for the agent…`), the
  agent's replies below it, and folds away when the cursor leaves them;
  threads the agent opened on the repo's files do the same. `enter` on a
  line with threads (the merge request's, your drafts, the agent's) opens
  them in a pane beside the diff, in place of the sidebar (alone on a page
  narrower than 100 columns): `j`/`k`, `pgup`/`pgdown`, `g`/`G` scroll it,
  `R`, `A`, `z`, `E`, `X` work as on the line, the editor opens in the
  pane, and `esc` closes it. `R` on a line of such a thread writes a reply to the agent
  (`esc` then `enter` sends it). A permission prompt shows below the page
  (`y`/`n` answer it; a question needs the chat). `esc` goes back to the chat.
- **Merge request drafts:** with a merge request, `m` writes a draft comment
  on the selected lines instead (`esc` then `enter` saves it). Drafts are
  visible only to you until you submit. GitLab keeps them on the forge as
  draft notes: drafts written in its web UI show here too, on open and on
  `r`, and the other way round; one on the merge request as a whole is a
  `general` entry of the Overview, published with the review. Forgejo drafts stay on this machine, in the
  state dir (`.butterbot/drafts/`), until you submit: a pending review
  started through Forgejo's API puts a `Review in progress` entry in the pull
  request's timeline at once, which can't be removed. A Forgejo draft
  remembers the merge request head it was written on; once the head moved
  it is `stale` (in the Overview and under its lines), as its lines may have
  changed. `S` keeps stale drafts back; `E` then `enter` anchors one on the
  current head. Drafts are written only on `All changes`, as the forge
  anchors comments on the merge request's whole diff, and only while the
  local HEAD is the merge request's head; otherwise `m` says why not. A draft
  is on the side of the selection's last line (a removed line: the old
  side), on the whole range when every line is on that side. Drafts show
  under their lines (`✎ draft`) and on the Overview; on either, `E` edits
  one and `X` deletes it. `e` opens the file under the cursor in `$EDITOR`,
  at the cursor's line on the new side (a removed line: the next line kept).
  Saving, editing and deleting wait for the forge or the disk (`saving
  draft…` in the header); when it refuses, the editor keeps your text. On
  All changes, `A` on a line of a thread with the agent opens a draft on the
  thread's lines with the agent's last answer to edit.
- **Replies:** `R` writes a draft reply to a thread: in the Overview to the
  selected thread or general comment, in Changes to the thread on the
  cursor's line (of several, the first open one, else the first). It is a
  draft like any other, published with the review on `S`, and shows at the
  end of its thread (`✎ draft reply`), not as an entry of its own. A reply
  is anchored by its thread, so it can be written on any checkout and on
  any range that shows the thread. GitLab keeps it as a draft note replying
  to the discussion (`in_reply_to_discussion_id`), on a line or not.
  Forgejo's is a local draft on the thread's path, side and line, which
  Forgejo groups into the thread when the review is posted. As Forgejo puts
  it on that line number of the current diff, an outdated thread takes no
  reply from butterbot (`R` says to reply in the web UI), and a reply goes
  `stale` like a draft once the head moved: `E` then `enter` anchors it on
  the current head if its thread is not outdated by then. Forgejo has no
  replies to the comments of the pull request's conversation, so `R` there
  says so. A reply whose discussion the forge no
  longer lists shows as its own entry, to edit or delete.
- **Resolving:** `z` resolves an open thread and reopens a resolved one, at
  once, as the forge's web page does (in Changes the thread on the cursor's
  line, as for `R`; in the Overview also a resolvable general comment of
  GitLab); the threads reload after. GitLab: `PUT …/discussions/:id` with
  `resolved`, for resolvable discussions. Forgejo: `POST
  …/pulls/comments/{id}/resolve` or `/unresolve`, which Forgejo's API has
  only after v17; older ones answer that the API cannot resolve threads.
  Resolving needs the right to (the merge request's author or a writer of
  the repo); a refusal shows as a notice.
- **Comments on several lines:** threads, drafts and comments to the agent
  that span several lines get a bar over each of their lines (`▐`, in the
  side-by-side layout in the column of their side), and threads and drafts
  name the range in their header (`L12–15`, `old L3–4` on the old side). A
  comment to the agent on one line keeps its `●`.
- **Submitting:** `S` opens the submit dialog: the verdict (`tab` or `1` `2`
  `3`: comment, approve, request changes), the drafts to publish, and an
  optional summary (`i` writes it). `enter` finishes your review on the
  forge, like its "Finish review": the drafts, the summary and the verdict
  are published at once (GitLab: the summary as a note, then publish, then
  approve; Forgejo: one review with the drafts as its comments, on the
  merge request's head, with `n comments on the diff.` as body when the
  summary is empty, as Forgejo needs one; then the local drafts are
  removed). Stale drafts are not published and stay (`n stale drafts kept`).
  A comment needs a draft or a summary. On success the threads, drafts and
  general comments reload; on failure (e.g. a rejected token, or Forgejo refusing to approve
  your own pull request) the drafts stay.
- **Pushed or not:** when the local HEAD is not the merge request's head,
  the header says so on the right: `local HEAD ahead of the MR (pushed:
  abc1234)`, `MR is 3 commits ahead of your checkout (pushed: abc1234)`, `MR
  diverged from your checkout (pushed: abc1234)`, or `MR head not fetched`
  when the repo lacks that commit. New drafts then wait for a checkout at
  the merge request's head; reading, threads and asking the agent work. Commits
  the merge request's head lacks have `↑` in the sidebar.

To review: `:changes`, move into the diff, `v` to start a selection, `j`/`k`
to extend it, `c` to comment (the editor opens in insert mode), `esc` then
`enter` sends it; a commented line gets `●`, commented lines a bar `▐`.
The cursor's line is set off with the header's background. With the cursor
on a line of a thread with the agent, the thread shows below the diff and
`R` replies in it. A click on a comment or thread line in the chat opens the
thread: on the review page for a comment made there, else in Changes on
the comment's turn (a thread the agent opened: the latest turn, else all of
its changes).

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
| `:review` / `:review <repo>` | review a repo's checked-out branch; lists the repos when there are several |
| `:usage` | context size per agent, session totals, rate limits |
| `:models` / `:model` | list the agent's models to switch to one |
| `:model <name>` | switch the model by ID or name, matched loosely (`opus 5.5`) |
| `:sessions` / `:session` | list the workspace's sessions to switch to one, or to a new session |
| `:session <id>` / `:session new` | switch to a session by ID or ID prefix, or to a new one; asks first while a turn or background tasks run |
| `:mcps` | the agent's MCP servers: state, scope, tools (`enter`); `a` signs in (OAuth), `c` reconnects, `r` refreshes |
| `:forges` | the forges of `forges.json`: list, add, edit, delete, test their tokens (see [Editing and testing forges](#editing-and-testing-forges-forges)) |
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
| `<` / `>` | move the separator between chat and pane, if side by side | same |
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
| `t` | cycle turn / tool call / agent | same |
| `[` / `]` | earlier / later turn, tool call or agent | same |
| `r` | reload | same |
| `v` / `c` | — | start a selection / comment |
| `R` | — | reply to the thread on the cursor's line |
| `D` / `S` | full host view / side by side | same |

`D` suspends the TUI and runs `git diff` on the snapshots with your pager; `S`
does the same side by side (delta only).

Review page, both tabs: `1` / `2` Overview / Changes, `y` / `n` answer a
permission prompt, `S` submit, `M` choose another merge request, `r` reload, `<` / `>`
move the separator between list and detail, or sidebar and diff, `:`
commands.

| Key | Overview: list | Overview: detail |
|-----|----------------|------------------|
| `j` / `k` | next / previous entry | scroll a line |
| `g` / `G` | first / last entry | top / bottom |
| `tab` / `l` | into the detail | `tab` back to the list |
| `h` / `esc` | `esc` back to the chat | back to the list |
| `ctrl+d` / `ctrl+u` | scroll the detail half a page | same |
| `pgdown` / `pgup` | scroll the detail a page | same |
| `enter` | on a line comment: show it in Changes, on All changes | same |
| `e` | on a line comment: open its file in `$EDITOR` at its line | same |
| `E` / `X` | on a draft: edit / delete it; on a thread or general comment: its latest draft reply | same |
| `R` | on a thread or general comment: write a draft reply | same |
| `z` | on a thread or general comment: resolve / unresolve it | same |
| `q` | back to the chat | same |

| Key | Changes: sidebar | Changes: diff |
|-----|---------|------|
| `j` / `k` | select a range or file; a file shows at once | move the cursor; extend a selection |
| `enter` | show the selected range; on a file: into the diff | — |
| `l` / `tab` | into the diff | `l` side by side: right column; `tab` back to the sidebar |
| `h` / `esc` | — | back to the sidebar (`h` side by side: left column); `esc` first ends a selection |
| `g` / `G` | first / last row | top / bottom |
| `[` / `]` | earlier / later commit | same |
| `s` | unified / side by side | same |
| `v` | — | start or end a selection |
| `c` | — | comment on the selection, or the cursor's line; `esc` then `enter` sends it |
| `m` | — | MR draft on the selection, or the cursor's line |
| `e` | open the shown file in `$EDITOR` | same, at the cursor's line |
| `E` / `X` | — | edit / delete the draft (or draft reply) on the cursor's line |
| `R` | — | reply to the thread with the agent on the cursor's line, else a draft reply to the MR thread there |
| `enter` | — | open the cursor's line's threads in a scrollable pane beside the diff; `esc` closes it |
| `A` | — | MR draft with the agent's answer in the cursor line's thread (All changes) |
| `z` | — | resolve / unresolve the thread on the cursor's line |
| `y` / `n` | answer a permission prompt shown below the page | same |
| `M` | choose another of HEAD's merge requests | same |
| `r` | read the branch, merge request and threads again | same |
| `esc` / `q` | back to the chat | `q`: back to the chat |

Mouse mode is on by default: clicks on a `⚙` or turn line open the pane there,
clicks in the pane select tabs, calls, files, lines and agents, a click on a
subagent's header leads back, and the wheel
scrolls. Dragging a separator `│` (chat and pane, the Overview's list and
detail, the Changes tab's sidebar and diff) resizes the two sides live, a
double click on it puts it back; each side keeps at least 20 columns, and
the widths stay for the session, kept within a resized window. Without
mouse mode `<` and `>` move them. `:mouse off` turns it off, so the
terminal's text selection works.

## License

[Apache License 2.0](LICENSE)
