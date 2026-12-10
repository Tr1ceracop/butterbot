package fsstate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const (
	logExtension  = ".jsonl"
	lockExtension = ".lock"
)

// ConversationStore keeps one JSON-lines log per session under
// <dir>/<sessionID>.jsonl.
type ConversationStore struct {
	dir                string
	describeLegacyTool ToolDescriber
}

// ToolDescriber reads a tool call logged without its action, by the
// agent that wrote such logs.
type ToolDescriber func(toolName string, input map[string]any) domain.ToolAction

var _ port.ConversationStore = (*ConversationStore)(nil)

// NewConversationStore fills the actions of old tool calls with
// describeLegacyTool; nil marks them domain.ToolOther.
func NewConversationStore(dir string, describeLegacyTool ToolDescriber) *ConversationStore {
	return &ConversationStore{dir: dir, describeLegacyTool: describeLegacyTool}
}

type logRecord struct {
	Kind  string          `json:"kind"`
	Entry json.RawMessage `json:"entry"`
}

func (store *ConversationStore) Sessions() ([]domain.SessionSummary, error) {
	dirEntries, err := os.ReadDir(store.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sessions []domain.SessionSummary
	for _, dirEntry := range dirEntries {
		sessionID, isLog := strings.CutSuffix(dirEntry.Name(), logExtension)
		if !isLog || !dirEntry.Type().IsRegular() || domain.ValidateSessionID(sessionID) != nil {
			continue
		}
		info, err := dirEntry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		summary, err := store.summarize(sessionID)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		summary.LastUsed = info.ModTime()
		sessions = append(sessions, summary)
	}
	sort.SliceStable(sessions, func(left, right int) bool {
		return sessions[left].LastUsed.After(sessions[right].LastUsed)
	})
	return sessions, nil
}

// summarize reads a log's first message, turns and starting directory. Lines it cannot read
// are skipped: one damaged log must not hide the others.
func (store *ConversationStore) summarize(sessionID string) (domain.SessionSummary, error) {
	summary := domain.SessionSummary{ID: sessionID}
	logFile, err := os.Open(store.logPath(sessionID))
	if err != nil {
		return summary, err
	}
	defer logFile.Close()
	summary.InUse, err = store.inUse(sessionID)
	if err != nil {
		return summary, err
	}
	reader := bufio.NewReader(logFile)
	for {
		line, readErr := reader.ReadBytes('\n')
		var record logRecord
		if json.Unmarshal(line, &record) == nil {
			switch record.Kind {
			case "session_origin":
				var origin domain.SessionOrigin
				if summary.AgentDir == "" && json.Unmarshal(record.Entry, &origin) == nil {
					summary.AgentDir = origin.AgentDir
				}
			case "turn_recorded":
				summary.Turns++
			case "user_text":
				var text domain.UserText
				if summary.FirstMessage == "" && json.Unmarshal(record.Entry, &text) == nil {
					summary.FirstMessage = text.Text
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			return summary, nil
		}
		if readErr != nil {
			return summary, readErr
		}
	}
}

// inUse tries a shared flock on the session's lock. A Lock of the session
// in that instant fails as in use; the window is a few syscalls.
func (store *ConversationStore) inUse(sessionID string) (bool, error) {
	lockFile, err := os.Open(filepath.Join(store.dir, sessionID+lockExtension))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, err
	}
	return false, syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
}

func (store *ConversationStore) Lock(sessionID string) (func() error, error) {
	if err := domain.ValidateSessionID(sessionID); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(store.dir, 0o755); err != nil {
		return nil, err
	}
	lockFile, err := os.OpenFile(filepath.Join(store.dir, sessionID+lockExtension), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lockFile.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s: %w", sessionID, domain.ErrSessionInUse)
		}
		return nil, err
	}
	// The lock file stays: removing it would let a later locker flock a new
	// inode while another process still holds the old one.
	release := func() error {
		unlockErr := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		return errors.Join(unlockErr, lockFile.Close())
	}
	return release, nil
}

func (store *ConversationStore) Append(sessionID string, entry domain.ChatEntry) error {
	if err := domain.ValidateSessionID(sessionID); err != nil {
		return err
	}
	line, err := encodeEntry(entry)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(store.dir, 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(store.logPath(sessionID), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if err := appendAfterTornLine(logFile, line); err != nil {
		logFile.Close()
		return err
	}
	return logFile.Close()
}

// appendAfterTornLine drops a final line cut short by a crash mid-write, so
// the new line does not join it and turn into a corrupt middle line.
func appendAfterTornLine(logFile *os.File, line []byte) error {
	info, err := logFile.Stat()
	if err != nil {
		return err
	}
	end, err := endOfLastLine(logFile, info.Size())
	if err != nil {
		return err
	}
	if end != info.Size() {
		if err := logFile.Truncate(end); err != nil {
			return err
		}
	}
	_, err = logFile.WriteAt(line, end)
	return err
}

// endOfLastLine returns the offset just after the file's last '\n', or 0.
func endOfLastLine(logFile *os.File, size int64) (int64, error) {
	chunk := make([]byte, 4096)
	for chunkEnd := size; chunkEnd > 0; {
		chunkStart := max(chunkEnd-int64(len(chunk)), 0)
		window := chunk[:chunkEnd-chunkStart]
		if _, err := logFile.ReadAt(window, chunkStart); err != nil {
			return 0, err
		}
		if newline := bytes.LastIndexByte(window, '\n'); newline >= 0 {
			return chunkStart + int64(newline) + 1, nil
		}
		chunkEnd = chunkStart
	}
	return 0, nil
}

func (store *ConversationStore) Load(sessionID string) ([]domain.ChatEntry, error) {
	if err := domain.ValidateSessionID(sessionID); err != nil {
		return nil, err
	}
	path := store.logPath(sessionID)
	logFile, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer logFile.Close()

	reader := bufio.NewReader(logFile)
	var entries []domain.ChatEntry
	var pendingErr error
	for lineNumber := 1; ; lineNumber++ {
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, readErr
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			// A parse error only counts once another line follows it: the last
			// line may be cut short by a crash mid-write.
			if pendingErr != nil {
				return nil, pendingErr
			}
			entry, known, err := store.decodeEntry(line)
			switch {
			case err != nil:
				pendingErr = fmt.Errorf("%s:%d: %w", path, lineNumber, err)
			case known:
				entries = append(entries, entry)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return entries, nil
		}
	}
}

func (store *ConversationStore) logPath(sessionID string) string {
	return filepath.Join(store.dir, sessionID+logExtension)
}

func encodeEntry(entry domain.ChatEntry) ([]byte, error) {
	var kind string
	switch entry.(type) {
	case domain.SessionOrigin:
		kind = "session_origin"
	case domain.UserText:
		kind = "user_text"
	case domain.UserComments:
		kind = "user_comments"
	case domain.AgentReply:
		kind = "agent_reply"
	case domain.ToolCalled:
		kind = "tool_called"
	case domain.ToolFinished:
		kind = "tool_finished"
	case domain.PermissionAnswered:
		kind = "permission_answered"
	case domain.TurnRecorded:
		kind = "turn_recorded"
	case domain.TaskUpdated:
		kind = "task_updated"
	case domain.SubagentIdentified:
		kind = "subagent_identified"
	case domain.ThreadOpened:
		kind = "thread_opened"
	case domain.ThreadReplied:
		kind = "thread_replied"
	case domain.ThreadResolved:
		kind = "thread_resolved"
	default:
		return nil, fmt.Errorf("unknown chat entry %T", entry)
	}
	encodedEntry, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	line, err := json.Marshal(logRecord{Kind: kind, Entry: encodedEntry})
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

// decodeEntry reports known=false for a kind written by a newer version.
func (store *ConversationStore) decodeEntry(line []byte) (entry domain.ChatEntry, known bool, err error) {
	var record logRecord
	if err := json.Unmarshal(line, &record); err != nil {
		return nil, false, err
	}
	switch record.Kind {
	case "session_origin":
		return decodeAs[domain.SessionOrigin](record.Entry)
	case "user_text":
		return decodeAs[domain.UserText](record.Entry)
	case "user_comments":
		return decodeAs[domain.UserComments](record.Entry)
	case "agent_reply":
		return decodeAs[domain.AgentReply](record.Entry)
	case "tool_called":
		return store.decodeToolCalled(record.Entry)
	case "tool_finished":
		return decodeToolFinished(record.Entry)
	case "permission_answered":
		return decodeAs[domain.PermissionAnswered](record.Entry)
	case "turn_recorded":
		return decodeAs[domain.TurnRecorded](record.Entry)
	case "task_updated":
		return decodeAs[domain.TaskUpdated](record.Entry)
	case "subagent_identified":
		return decodeAs[domain.SubagentIdentified](record.Entry)
	case "thread_opened":
		return decodeAs[domain.ThreadOpened](record.Entry)
	case "thread_replied":
		return decodeAs[domain.ThreadReplied](record.Entry)
	case "thread_resolved":
		return decodeAs[domain.ThreadResolved](record.Entry)
	default:
		return nil, false, nil
	}
}

func decodeAs[Entry domain.ChatEntry](encoded json.RawMessage) (domain.ChatEntry, bool, error) {
	var entry Entry
	if err := json.Unmarshal(encoded, &entry); err != nil {
		return nil, false, err
	}
	return entry, true, nil
}

func (store *ConversationStore) decodeToolCalled(encoded json.RawMessage) (domain.ChatEntry, bool, error) {
	var called domain.ToolCalled
	if err := json.Unmarshal(encoded, &called); err != nil {
		return nil, false, err
	}
	if called.Action.Kind == "" {
		called.Action = domain.ToolAction{Kind: domain.ToolOther}
		if store.describeLegacyTool != nil {
			called.Action = store.describeLegacyTool(called.Name, called.Input)
		}
	}
	return called, true, nil
}

// legacyToolFinished reads the command output that older logs keep
// under Bash.
type legacyToolFinished struct {
	domain.ToolFinished
	Bash *domain.CommandOutput
}

func decodeToolFinished(encoded json.RawMessage) (domain.ChatEntry, bool, error) {
	var finished legacyToolFinished
	if err := json.Unmarshal(encoded, &finished); err != nil {
		return nil, false, err
	}
	if finished.Command == nil {
		finished.Command = finished.Bash
	}
	return finished.ToolFinished, true, nil
}
