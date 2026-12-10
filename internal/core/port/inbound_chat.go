package port

import (
	"context"
	"io"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type ChatOptions struct {
	// SessionID resumes that session, or the only one whose ID starts with
	// it; empty starts a new session.
	SessionID string
	// Continue resumes the most recently used session no other process
	// holds; it ignores SessionID.
	Continue bool
	// Yolo runs every tool without asking.
	Yolo bool
	// AgentArgs go to the agent's command line.
	AgentArgs []string
	// Warnings receives notes from opening the workspace; nil drops them.
	Warnings io.Writer
}

type DiffScopeKind int

const (
	// ScopeTurn runs from the turn's start to the next turn's start, or to
	// now for the latest turn.
	ScopeTurn DiffScopeKind = iota
	// ScopeToolCall runs from the call's start to its end, or to now while
	// it runs.
	ScopeToolCall
	// ScopeAgent is the changes of the agent's own finished tool calls,
	// without the changes made in between by others.
	ScopeAgent
	// ScopeWorktree runs from where a subagent's worktree left its repo to
	// the worktree now, for a subagent with a worktree of its own.
	ScopeWorktree
)

// DiffScope selects what a ChatSession.Diff compares.
type DiffScope struct {
	Kind DiffScopeKind
	// Turn is the index of a ScopeTurn.
	Turn int
	// ToolUseID is the call of a ScopeToolCall.
	ToolUseID string
	// Agent is the subagent call of a ScopeAgent, empty for the main agent,
	// or of a ScopeWorktree.
	Agent string
}

// DiffTarget narrows a rendered diff or host view to one repo, or one file
// of it. Empty fields mean all; a Path needs a Repo.
type DiffTarget struct {
	Repo string
	// Path is relative to the repo, as FileDiff.Path() reports it.
	Path string
}

// Chat talks to the workspace's agent and keeps the session's log.
type Chat interface {
	Open(ctx context.Context, options ChatOptions) (ChatSession, error)
	// Sessions lists the workspace's logged sessions, most recently used first.
	Sessions() ([]domain.SessionSummary, error)
}

type ChatSession interface {
	Workspace() domain.Workspace
	// Capabilities are the agent's.
	Capabilities() domain.AgentCapabilities
	// SessionID is the session the chat is logged under; a new session has
	// none until the agent reports it.
	SessionID() string
	// History is the log of earlier runs of a resumed session.
	History() []domain.ChatEntry
	// Updates ends with domain.AgentStopped and is then closed.
	Updates() <-chan domain.ChatUpdate
	// Send queues a message; it goes to the agent when the previous turn is done.
	Send(ctx context.Context, text string) error
	// SendReview queues review comments, with optional text, as one message;
	// it assigns the comments' IDs.
	SendReview(ctx context.Context, comments []domain.ReviewComment, text string) error
	// ReplyToThread queues the user's answer in a thread, like SendReview.
	ReplyToThread(ctx context.Context, threadID, body string) error
	// Threads are the session's threads with the agent, history included.
	Threads() []domain.AgentThread
	AnswerPermission(ctx context.Context, requestID string, decision domain.PermissionDecision) error
	// Interrupt stops the current turn and drops queued messages; an agent
	// without the Interrupt capability only loses the queue.
	Interrupt(ctx context.Context) error
	// Models lists the agent's models; empty without the ModelChoice
	// capability. It waits on the agent: keep it off the UI loop.
	Models(ctx context.Context) ([]domain.AgentModel, error)
	// SetModel switches the agent's model, named as domain.FindModel takes
	// it or as the agent knows it, and publishes domain.ModelChanged. It
	// waits on the agent: keep it off the UI loop.
	SetModel(ctx context.Context, model string) (domain.AgentModel, error)
	// MCPServers lists the agent's MCP servers in the agent's order; empty
	// without the MCPServers capability. It waits on the agent: keep it off
	// the UI loop.
	MCPServers(ctx context.Context) ([]domain.MCPServer, error)
	// ReconnectMCPServer reads the server's configuration anew and connects
	// it. Like the other MCP calls it waits on the agent.
	ReconnectMCPServer(ctx context.Context, name string) error
	// ReloadMCPServers reconnects every server not disabled and lists them
	// anew. Servers added to the configuration since the agent started are
	// not among them.
	ReloadMCPServers(ctx context.Context) ([]domain.MCPServer, error)
	// SignInMCPServer starts an OAuth sign-in to the server.
	SignInMCPServer(ctx context.Context, name string) (domain.MCPSignIn, error)
	// FinishMCPSignIn hands the agent the URL the browser was redirected to.
	FinishMCPSignIn(ctx context.Context, name, redirectURL string) error
	// Turns lists the session's recorded turns, history included.
	Turns() []domain.Turn
	// RunningTurn is the index of the turn under way, 0 when none is.
	RunningTurn() int
	Diff(ctx context.Context, scope DiffScope) ([]domain.FileDiff, error)
	// RenderDiff is Diff coloured like the host shows it, one RenderedDiff
	// per repo with changes; their Files agree with Diff's. Scopes ending now
	// look at the worktrees at each call, so separate calls may differ while
	// the agent works. Runs git and the diff filter: keep it off the UI loop.
	RenderDiff(ctx context.Context, scope DiffScope, target DiffTarget) ([]domain.RenderedDiff, error)
	// HostDiffView is the command for `git diff` through the host's pager;
	// it needs target.Repo. sideBySide may fail with domain.ErrNoSideBySide.
	HostDiffView(ctx context.Context, scope DiffScope, target DiffTarget, sideBySide bool) (domain.HostCommand, error)
	// FilePath is where target's file is on disk now: in its repo, or in
	// the subagent's worktree for a ScopeWorktree. It needs target.Path.
	FilePath(scope DiffScope, target DiffTarget) (string, error)
	// RenderChange colours an uncommitted edit, e.g. a permission preview.
	RenderChange(ctx context.Context, change domain.FileChange) (domain.RenderedDiff, error)
	// Close interrupts a running turn, stops the agent and releases the
	// session; an agent slow to stop is killed.
	Close() error
	// Kill is Close without waiting: it kills the agent at once and records
	// a running turn as stopped.
	Kill() error
}
