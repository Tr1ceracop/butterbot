package domain

import "time"

// AgentEvent is something the agent reports while it runs.
type AgentEvent interface {
	agentEvent()
}

// SessionStarted is reported once per process, as soon as the agent knows
// its session; a resumed session keeps its ID.
type SessionStarted struct {
	SessionID string
	Model     string
}

// TextDelta and ThinkingDelta stream parts of a reply; the complete block
// follows as AgentText or AgentThinking.
type TextDelta struct {
	Text string
}

type ThinkingDelta struct {
	Text string
}

// ParentToolUseID is set on events from a subagent, naming the tool call
// that started it.
type AgentText struct {
	Text            string
	ParentToolUseID string
}

type AgentThinking struct {
	Text            string
	ParentToolUseID string
}

// ToolUse is a tool call. Name and Input are the agent's own; Action is
// what the call does in terms the chat understands.
type ToolUse struct {
	ID              string
	Name            string
	Input           map[string]any
	Action          ToolAction
	ParentToolUseID string
}

// ToolResult carries the tool's output as text, and for shell commands,
// file changes and subagents also structured.
type ToolResult struct {
	ToolUseID       string
	Kind            ToolKind
	IsError         bool
	Text            string
	ParentToolUseID string
	Command         *CommandOutput
	Edit            *FileEdit
	Subagent        *SubagentRun
	NotRun          NotRunKind
}

// NotRunKind says why a call did not run, or not to its end; empty for a
// call that ran.
type NotRunKind string

const (
	NotRunDenied      NotRunKind = "denied"
	NotRunInterrupted NotRunKind = "interrupted"
)

// CommandOutput is a shell command's result. When the agent reports a
// failed command only as text, the streams are empty, ExitCode is set and
// the text holds stdout and stderr merged.
type CommandOutput struct {
	Stdout      string
	Stderr      string
	Interrupted bool
	ExitCode    int
}

// FileEdit is a change the agent made to one file; a created file is all
// added lines.
type FileEdit struct {
	Path    string
	Created bool
	Hunks   []Hunk
}

// SubagentRun is how a subagent call ended. Status is the agent's own word
// for it; a subagent that runs on in the background has no Report yet.
type SubagentRun struct {
	AgentType    string
	Status       string
	Report       string
	ToolUseCount int
	Duration     time.Duration
	// Worktree is where a subagent in a worktree of its own left its
	// changes; nil when the agent removed it for having none.
	Worktree *AgentWorktree `json:",omitempty"`
}

// AgentWorktree is a worktree of a workspace repo that a subagent works in
// instead of the workspace, on a branch of its own.
type AgentWorktree struct {
	Path   string
	Branch string
}

type TurnStatus int

const (
	TurnSucceeded TurnStatus = iota
	// TurnFailed covers interrupts as well as errors.
	TurnFailed
)

// TurnEnded closes the reply to one message.
type TurnEnded struct {
	Status   TurnStatus
	Result   string
	CostUSD  float64
	Duration time.Duration
}

// PermissionRequested waits for an answer through the session.
type PermissionRequested struct {
	RequestID   string
	ToolUseID   string
	Tool        string
	Description string
	Input       map[string]any
	Action      ToolAction
}

// TurnBegan reports that the agent started a turn, for a sent message or
// on its own, e.g. to react to a finished background task. It comes before
// the turn's other events and ends with TurnEnded.
type TurnBegan struct{}

// MessageTaken reports that the agent took the oldest sent message not yet
// taken. At a turn's start, the turn answers it; a turn without one was
// started by the agent itself. An agent with MidTurnMessages also takes
// messages inside a running turn, between its tool calls.
type MessageTaken struct{}

// TaskChanged reports work the agent runs beside its turns: a background
// subagent or a background command.
type TaskChanged struct {
	Task Task
}

// SubagentStarted gives a subagent call the agent's own ID for the
// subagent, the one a message to it names.
type SubagentStarted struct {
	ToolUseID string
	AgentID   string
	// Worktree is set for a subagent working in a worktree of its own.
	Worktree *AgentWorktree
}

// ReviewToolCalled is the agent's call of a review tool, waiting for an
// answer through the session's AnswerReviewTool.
type ReviewToolCalled struct {
	CallID    string
	ToolUseID string
	Call      ReviewCall
}

// AgentWarning is a line the agent's process wrote to stderr.
type AgentWarning struct {
	Text string
}

// AgentExited is the last event; Err is nil for a clean exit.
type AgentExited struct {
	Err error
}

func (SessionStarted) agentEvent()      {}
func (TextDelta) agentEvent()           {}
func (ThinkingDelta) agentEvent()       {}
func (AgentText) agentEvent()           {}
func (AgentThinking) agentEvent()       {}
func (ToolUse) agentEvent()             {}
func (ToolResult) agentEvent()          {}
func (TurnEnded) agentEvent()           {}
func (TurnBegan) agentEvent()           {}
func (MessageTaken) agentEvent()        {}
func (TaskChanged) agentEvent()         {}
func (SubagentStarted) agentEvent()     {}
func (PermissionRequested) agentEvent() {}
func (ReviewToolCalled) agentEvent()    {}
func (AgentWarning) agentEvent()        {}
func (AgentExited) agentEvent()         {}

type PermissionDecision struct {
	Allow bool
	// Reason tells the agent why it was denied.
	Reason string
	// Answers holds, for a question call allowed, each question's chosen
	// option labels or the user's own text, in the questions' order.
	Answers [][]string
}

// AgentLaunch is how the agent is started in the workspace root.
type AgentLaunch struct {
	// ResumeSessionID continues that session; empty starts a new one.
	ResumeSessionID string
	// SkipPermissions runs every tool without asking.
	SkipPermissions bool
	// SystemPrompt is added to the agent's own.
	SystemPrompt string
	// ReadOnly limits the agent to tools that read the workspace.
	ReadOnly bool
	// ReviewTools offers the agent the review tools, see the ReviewTools
	// capability.
	ReviewTools bool
	// Cost picks the agent's model by price; the agent's adapter maps it to a model.
	Cost Cost
	// ExtraArgs go to the agent's command line as they are.
	ExtraArgs []string
}

// AgentCapabilities says what an agent supports beyond sending messages.
type AgentCapabilities struct {
	// Resume continues an earlier session by its ID.
	Resume bool
	// PermissionPrompts asks before tool calls, unless SkipPermissions.
	PermissionPrompts bool
	// Interrupt stops a turn and keeps the session.
	Interrupt bool
	// MidTurnMessages takes messages sent during a turn into that turn; an
	// agent without it gets each message only once the turn ended.
	MidTurnMessages bool
	// ModelChoice lists the agent's models and switches between them
	// while it runs.
	ModelChoice bool
	// MCPServers lists the agent's MCP servers and their state.
	MCPServers bool
	// ReviewTools lets the agent answer review comments in their threads,
	// open threads and resolve them, through ReviewToolCalled.
	ReviewTools bool
}

// Cost is a price tier, so callers can pick a model without naming one of
// a particular agent.
type Cost string

const (
	CostDefault Cost = ""
	CostCheap   Cost = "cheap"
)

var Costs = []Cost{CostDefault, CostCheap}
