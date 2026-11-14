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

type ToolUse struct {
	ID              string
	Name            string
	Input           map[string]any
	ParentToolUseID string
}

// ToolResult carries the tool's output as text, and for shell commands and
// file changes also structured.
type ToolResult struct {
	ToolUseID       string
	IsError         bool
	Text            string
	ParentToolUseID string
	Bash            *BashOutput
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

// BashOutput is a shell command's result. Claude reports a failed command
// only as text: then the streams are empty, ExitCode is set and the text
// holds stdout and stderr merged.
type BashOutput struct {
	Stdout      string
	Stderr      string
	Interrupted bool
	ExitCode    int
}

// FileEdit is a change Claude made to one file; a created file is all
// added lines.
type FileEdit struct {
	Path    string
	Created bool
	Hunks   []Hunk
}

// SubagentRun is how a subagent call ended. Status is Claude's, e.g.
// "completed", or "async_launched" for a subagent that runs on in the
// background; Report is then empty.
type SubagentRun struct {
	AgentType    string
	Status       string
	Report       string
	ToolUseCount int
	Duration     time.Duration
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
func (PermissionRequested) agentEvent() {}
func (AgentWarning) agentEvent()        {}
func (AgentExited) agentEvent()         {}

type PermissionDecision struct {
	Allow bool
	// Reason tells the agent why it was denied.
	Reason string
}

// AgentLaunch is how the agent is started in the workspace root.
type AgentLaunch struct {
	// ResumeSessionID continues that session; empty starts a new one.
	ResumeSessionID string
	// SkipPermissions runs every tool without asking.
	SkipPermissions bool
	// SystemPrompt is appended to the agent's own.
	SystemPrompt string
	ExtraArgs    []string
}

// Argv is the flags appended to the agent command: stream-json both ways,
// so the caller writes messages and answers to stdin and reads events from stdout.
func (launch AgentLaunch) Argv() []string {
	argv := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
	}
	if launch.SkipPermissions {
		argv = append(argv, "--dangerously-skip-permissions")
	} else {
		argv = append(argv, "--permission-prompt-tool", "stdio")
	}
	if launch.SystemPrompt != "" {
		argv = append(argv, "--append-system-prompt", launch.SystemPrompt)
	}
	if launch.ResumeSessionID != "" {
		argv = append(argv, "--resume", launch.ResumeSessionID)
	}
	return append(argv, launch.ExtraArgs...)
}
