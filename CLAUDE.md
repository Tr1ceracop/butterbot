# CLAUDE.md

`butterbot` is a terminal front end for a coding agent: chat, tool calls,
per-turn diffs, line-level review comments. The agent sits behind
`port.AgentLauncher`; Claude Code (`claude -p` stream-json) is its only adapter. It runs in any directory; meeseeks runs it against the agent in its sandboxes.

Vocabulary: the *workspace* is the directory butterbot watches (its root) and
the git repos it holds; the *agent dir* is where the agent runs, the root or a
directory inside it; the *state dir* is `.butterbot/` (or `--state`) with
`sessions/<workspace key>/` and `snapshots/` (shareable across workspaces).

## Architecture: hexagonal (ports & adapters)

> Imports point inward, toward the core. The core imports nothing from the outer rings.

| Ring | Directory | Contains | May import |
|------|-----------|----------|------------|
| Core | `internal/core/` | `domain/` model + rules, `port/` interfaces, `service/` use cases | stdlib + `core/` |
| Adapters | `internal/adapter/` | `inbound/` (driving: `cli`, `tui`) + `outbound/` (driven: `claudecode`, `git`, `fsstate`, `localprocess`) | `core`, `platform` |
| Platform | `internal/platform/` | raw transports (`gitexec`: runs the git CLI) | stdlib, **not** `core` |
| Composition root | `internal/app/` | wiring | everything |

- Ports live in `core/port/`, one file per topic: `inbound_<topic>.go` (core offers),
  `outbound_<topic>.go` (core needs). Inbound vs outbound = who initiates the call.
- Name ports by what they do: `…Store` (persists), `…Source` (reads), `…Launcher`/`…Spawner` (starts).
- Use cases depend on ports only; concrete wiring happens only in `internal/app`.
- Core unit tests use in-test fakes; `internal/app` tests run the real adapters against temp git repos.
- `internal/arch/guard_test.go` enforces the dependency rule.
- `cmd/butterbot/main.go` stays thin: `app.Run(ctx)`.
- Agent specifics (command line, stream format, tool names) stay in the agent's
  adapter. It reads each tool call into a `domain.ToolAction` (kind + structured
  input); core and TUI switch on kinds, never on tool names.

## Commands

```bash
nix develop -c go test ./...
BUTTERBOT_CLAUDE_E2E=1 nix develop -c go test ./internal/app -run EndToEnd   # real claude, haiku, costs tokens
nix build      # vendorHash in flake.nix must be updated when go.mod deps change
```

The flake only sees git-tracked files: `git add` new files before `nix build`.

## Style

- Comments: minimal, default none. Only the non-obvious *why*; no change narration.
- Descriptive names, no single-letter variables (`session`, not `s`).

## Issues & PRs (Forgejo: `tr1ceracop/butterbot`)

- Releases are tracked as milestones (`v0.2.0`, …), not labels.
- Before working on an issue, make sure it is in a milestone. If it isn't, ask the user which one.
- Every PR goes in the same milestone as its issue.
- Label every PR with exactly one type: `bug`, `feature`, `refactor`, `chore`, `docs`, `ci`.
- The Forgejo MCP tools can't create milestones: use the API with `$FORGEJO_ACCESS_TOKEN`.
