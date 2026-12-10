package domain

import (
	"errors"
	"time"
	"unicode/utf8"
)

var (
	ErrSessionInUse     = errors.New("session is open in another butterbot")
	ErrInvalidSessionID = errors.New("session id must contain only letters, digits and '-'")
	ErrNoSuchTurn       = errors.New("no such turn")
)

// ValidateSessionID keeps session ids usable as file names.
func ValidateSessionID(sessionID string) error {
	if sessionID == "" {
		return ErrInvalidSessionID
	}
	for _, character := range sessionID {
		isLetter := character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
		if !isLetter && (character < '0' || character > '9') && character != '-' {
			return ErrInvalidSessionID
		}
	}
	return nil
}

// ChatEntry is one record of a session's log: what the chat shows when the
// session is opened again.
type ChatEntry interface {
	chatEntry()
}

type UserText struct {
	Text string
	At   time.Time
}

type AgentReply struct {
	Text            string
	ParentToolUseID string
}

// ToolCalled is logged when the call starts.
type ToolCalled struct {
	ID              string
	Name            string
	Input           map[string]any
	Action          ToolAction
	ParentToolUseID string
	At              time.Time
	// Before is the worktrees as the call started; nil for calls that
	// cannot change files.
	Before SnapshotSet `json:",omitempty"`
}

// ToolFinished keeps at most ToolOutputLimit bytes of each output: the
// text, stdout, stderr, the patch's lines and a subagent's report. Started is zero for a call
// this process did not see start, e.g. one from before a resume.
type ToolFinished struct {
	ToolUseID string
	IsError   bool
	Output    string
	Command   *CommandOutput
	Edit      *FileEdit
	Subagent  *SubagentRun
	NotRun    NotRunKind
	Truncated bool
	Started   time.Time
	Finished  time.Time
	// After is the worktrees as the call ended, when its start has a Before.
	After SnapshotSet `json:",omitempty"`
	// Stats sums up the changes from Before to After, for calls without an
	// Edit that changed files.
	Stats *TurnStats `json:",omitempty"`
}

// Duration is 0 when the start is unknown.
func (finished ToolFinished) Duration() time.Duration {
	if finished.Started.IsZero() || finished.Finished.IsZero() {
		return 0
	}
	return finished.Finished.Sub(finished.Started)
}

type PermissionAnswered struct {
	ToolUseID string
	Tool      string
	Allowed   bool
}

// TurnRecorded closes a turn. Its changes run from its Before to the next
// turn's Before.
type TurnRecorded struct {
	Turn Turn
}

// SessionOrigin logs where the agent ran when the session began.
type SessionOrigin struct {
	AgentDir string
}

// SubagentIdentified logs the agent's own ID for a subagent call.
type SubagentIdentified struct {
	ToolUseID string
	AgentID   string
	Worktree  *AgentWorktree `json:",omitempty"`
}

// TaskUpdated logs a background task's new state.
type TaskUpdated struct {
	Task Task
	At   time.Time
}

func (UserText) chatEntry()           {}
func (SessionOrigin) chatEntry()      {}
func (TaskUpdated) chatEntry()        {}
func (SubagentIdentified) chatEntry() {}
func (AgentReply) chatEntry()         {}
func (ToolCalled) chatEntry()         {}
func (ToolFinished) chatEntry()       {}
func (PermissionAnswered) chatEntry() {}
func (TurnRecorded) chatEntry()       {}

const ToolOutputLimit = 64 << 10

// NewToolFinished cuts each output to ToolOutputLimit on a rune boundary.
func NewToolFinished(result ToolResult, started, finished time.Time) ToolFinished {
	entry := ToolFinished{ToolUseID: result.ToolUseID, IsError: result.IsError, NotRun: result.NotRun, Started: started, Finished: finished}
	var cut bool
	entry.Output, cut = limitText(result.Text)
	entry.Truncated = entry.Truncated || cut
	if result.Command != nil {
		command := *result.Command
		command.Stdout, cut = limitText(command.Stdout)
		entry.Truncated = entry.Truncated || cut
		command.Stderr, cut = limitText(command.Stderr)
		entry.Truncated = entry.Truncated || cut
		entry.Command = &command
	}
	if result.Edit != nil {
		edit := *result.Edit
		edit.Hunks, cut = limitHunks(edit.Hunks)
		entry.Truncated = entry.Truncated || cut
		entry.Edit = &edit
	}
	if result.Subagent != nil {
		subagent := *result.Subagent
		subagent.Report, cut = limitText(subagent.Report)
		entry.Truncated = entry.Truncated || cut
		entry.Subagent = &subagent
	}
	return entry
}

func limitText(text string) (string, bool) {
	if len(text) <= ToolOutputLimit {
		return text, false
	}
	end := ToolOutputLimit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}

// limitHunks keeps whole lines while their texts fit into ToolOutputLimit.
func limitHunks(hunks []Hunk) ([]Hunk, bool) {
	budget := ToolOutputLimit
	kept := make([]Hunk, 0, len(hunks))
	for _, hunk := range hunks {
		for lineIndex, line := range hunk.Lines {
			budget -= len(line.Text) + 1
			if budget < 0 {
				hunk.Lines = hunk.Lines[:lineIndex]
				if lineIndex > 0 {
					kept = append(kept, hunk)
				}
				return kept, true
			}
		}
		kept = append(kept, hunk)
	}
	return kept, false
}

type Turn struct {
	// Index counts the session's turns from 1.
	Index int
	// ByAgent marks a turn the agent started on its own, without a message.
	ByAgent  bool
	Status   TurnStatus
	Result   string
	CostUSD  float64
	Duration time.Duration
	// Before is the worktrees as the turn began.
	Before SnapshotSet
	// Stats sums up the changes from Before to the turn's end; nil when unknown.
	Stats *TurnStats
}

// TurnStats sums up a turn's diff across all repos.
type TurnStats struct {
	FilesChanged int
	LinesAdded   int
	LinesRemoved int
}

func StatsOf(files []FileDiff) TurnStats {
	stats := TurnStats{FilesChanged: len(files)}
	for _, file := range files {
		for _, hunk := range file.Hunks {
			for _, line := range hunk.Lines {
				switch line.Kind {
				case LineAdded:
					stats.LinesAdded++
				case LineRemoved:
					stats.LinesRemoved++
				}
			}
		}
	}
	return stats
}

// TurnsOf lists the turns recorded in a log, in order.
func TurnsOf(entries []ChatEntry) []Turn {
	var turns []Turn
	for _, entry := range entries {
		if recorded, ok := entry.(TurnRecorded); ok {
			turns = append(turns, recorded.Turn)
		}
	}
	return turns
}

// ChatUpdate is something a chat's viewer should show as it happens.
type ChatUpdate interface {
	chatUpdate()
}

// EntryAdded carries an entry as it is logged.
type EntryAdded struct {
	Entry ChatEntry
}

// ReplyStreamed and ThinkingStreamed are parts of the reply in progress;
// the complete reply follows as an AgentReply entry.
type ReplyStreamed struct {
	Text string
}

type ThinkingStreamed struct {
	Text string
}

// SessionBound reports the session the chat is logged under, once known.
type SessionBound struct {
	SessionID string
	Model     string
}

// TurnStarted reports a turn the agent took up, for a message or on its
// own (ByAgent); the chat is busy until its TurnRecorded entry.
type TurnStarted struct {
	Index   int
	ByAgent bool
}

// TasksChanged reports the background tasks running now, after a change.
type TasksChanged struct {
	Running []Task
}

type PermissionAsked struct {
	Request PermissionRequested
}

type ChatWarning struct {
	Text string
}

// MessagesPending lists the messages the agent has not taken yet, oldest
// first, after each change; a taken message is logged where it was taken.
type MessagesPending struct {
	Messages []PendingMessage
}

// PendingMessage is waiting in the chat's queue, or Sent to the agent.
type PendingMessage struct {
	Text     string
	Comments int
	Sent     bool
}

// ModelChanged reports the model the agent switched to.
type ModelChanged struct {
	Model AgentModel
}

// AgentStopped is the last update; Err is nil for a clean exit.
type AgentStopped struct {
	Err error
}

func (EntryAdded) chatUpdate()       {}
func (ReplyStreamed) chatUpdate()    {}
func (ThinkingStreamed) chatUpdate() {}
func (SessionBound) chatUpdate()     {}
func (ModelChanged) chatUpdate()     {}
func (TurnStarted) chatUpdate()      {}
func (TasksChanged) chatUpdate()     {}
func (PermissionAsked) chatUpdate()  {}
func (ChatWarning) chatUpdate()      {}
func (AgentStopped) chatUpdate()     {}
func (MessagesPending) chatUpdate()  {}
