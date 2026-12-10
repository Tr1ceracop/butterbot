package fsstate

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestConversationStoreRoundTripsEveryKind(t *testing.T) {
	store := NewConversationStore(t.TempDir(), nil)
	entries := []domain.ChatEntry{
		domain.SessionOrigin{AgentDir: "/work/api"},
		domain.UserText{Text: "fix the bug", At: time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)},
		domain.UserComments{
			Comments: []domain.ReviewComment{{
				ID: "c2-1", Repo: "api", Path: "x.go", Turn: 2, Snapshot: "bbb222",
				Excerpt: []domain.DiffLine{
					{Kind: domain.LineRemoved, OldNo: 4, Text: "old"},
					{Kind: domain.LineAdded, NewNo: 4, Text: "new", NoNewlineAtEnd: true},
				},
				Body: "why?",
			}},
			Text: "and keep it short",
			At:   time.Date(2026, 11, 14, 9, 31, 0, 0, time.UTC),
		},
		domain.AgentReply{Text: "on it", ParentToolUseID: "parent-1"},
		domain.ToolCalled{
			ID:     "tool-1",
			Name:   "Bash",
			Input:  map[string]any{"command": "go test ./...", "timeout": 120.0, "flags": []any{"-v"}},
			Action: domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "go test ./...", WorkDir: "/w"}},
			At:     time.Date(2026, 11, 14, 9, 30, 1, 0, time.UTC),
		},
		domain.ToolFinished{
			ToolUseID: "tool-1", IsError: true, Output: "Exit code 1\nFAIL", Truncated: true,
			Command:  &domain.CommandOutput{Stdout: "out", Stderr: "err", Interrupted: true, ExitCode: 1},
			Started:  time.Date(2026, 11, 14, 9, 30, 1, 0, time.UTC),
			Finished: time.Date(2026, 11, 14, 9, 30, 3, 500, time.UTC),
		},
		domain.ToolFinished{ToolUseID: "tool-2", Output: "updated", Edit: &domain.FileEdit{
			Path: "/work/api/x.go", Created: true,
			Hunks: []domain.Hunk{{NewStart: 1, NewLines: 1, Lines: []domain.DiffLine{{Kind: domain.LineAdded, NewNo: 1, Text: "x"}}}},
		}},
		domain.ToolFinished{ToolUseID: "agent-1", Output: "see report", Subagent: &domain.SubagentRun{
			AgentType: "Explore", Status: "completed", Report: "# Found\nit", ToolUseCount: 7, Duration: 6624 * time.Millisecond,
		}},
		domain.PermissionAnswered{ToolUseID: "tool-1", Tool: "Bash", Allowed: true},
		domain.ToolFinished{ToolUseID: "tool-3", IsError: true, Output: "denied", NotRun: domain.NotRunDenied},
		domain.TurnRecorded{Turn: domain.Turn{
			Index:    1,
			Status:   domain.TurnFailed,
			Result:   "done",
			CostUSD:  0.25,
			Duration: 3 * time.Second,
			Before:   domain.SnapshotSet{"api": "aaa111"},
			Stats:    &domain.TurnStats{FilesChanged: 2, LinesAdded: 10, LinesRemoved: 3},
		}},
		domain.TaskUpdated{
			Task: domain.Task{
				ID: "b1", RunID: "run-2", ToolUseID: "tool-4", ParentID: "a1", Kind: domain.TaskCommand,
				Status: domain.TaskCompleted, Description: "wait", Report: "# Done",
			},
			At: time.Date(2026, 11, 14, 9, 32, 0, 0, time.UTC),
		},
		domain.SubagentIdentified{ToolUseID: "tool-4", AgentID: "a1"},
		domain.ThreadOpened{ThreadID: "a1", Repo: "api", Path: "x.go", FirstLine: 3, LastLine: 4, Body: "see", ToolUseID: "tool-6",
			At: time.Date(2026, 11, 14, 9, 33, 0, 0, time.UTC)},
		domain.ThreadReplied{ThreadID: "c1", Body: "done", FromChat: true, At: time.Date(2026, 11, 14, 9, 34, 0, 0, time.UTC)},
		domain.ThreadResolved{ThreadID: "a1", ToolUseID: "tool-7", At: time.Date(2026, 11, 14, 9, 35, 0, 0, time.UTC)},
		domain.ToolCalled{ID: "tool-5", Name: "Bash", Action: domain.ToolAction{Kind: domain.ToolCommand}, Before: domain.SnapshotSet{"api": "bbb222"}},
		domain.ToolFinished{ToolUseID: "tool-5", After: domain.SnapshotSet{"api": "ddd444"}},
		domain.TurnRecorded{Turn: domain.Turn{Index: 2, ByAgent: true, Before: domain.SnapshotSet{"api": "ddd444"}}},
	}
	for _, entry := range entries {
		if err := store.Append("session-1", entry); err != nil {
			t.Fatal(err)
		}
	}

	loaded, err := store.Load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, entries) {
		t.Errorf("got %#v\nwant %#v", loaded, entries)
	}
}

func TestConversationStoreLoadMissingLog(t *testing.T) {
	store := NewConversationStore(t.TempDir(), nil)
	entries, err := store.Load("absent")
	if err != nil || entries != nil {
		t.Errorf("got %v, %v; want nil, nil", entries, err)
	}
}

func TestConversationStoreSessionsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	store := NewConversationStore(dir, nil)
	sessionIDs := []string{"old", "newest", "middle"}
	ages := []time.Duration{3 * time.Hour, 1 * time.Hour, 2 * time.Hour}
	now := time.Now()
	for index, sessionID := range sessionIDs {
		if err := store.Append(sessionID, domain.AgentReply{Text: "hi"}); err != nil {
			t.Fatal(err)
		}
		modified := now.Add(-ages[index])
		if err := os.Chtimes(filepath.Join(dir, sessionID+".jsonl"), modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	release, err := store.Lock("lock-only")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	sessions, err := store.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := idsOf(sessions), []string{"newest", "middle", "old"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	unknown, err := NewConversationStore(filepath.Join(t.TempDir(), "absent"), nil).Sessions()
	if err != nil || unknown != nil {
		t.Errorf("got %v, %v; want nil, nil", unknown, err)
	}
}

func TestConversationStoreSummarizesSessions(t *testing.T) {
	dir := t.TempDir()
	store := NewConversationStore(dir, nil)
	entries := []domain.ChatEntry{
		domain.SessionOrigin{AgentDir: "/work/api"},
		domain.AgentReply{Text: "hello"},
		domain.UserText{Text: "fix the bug"},
		domain.TurnRecorded{Turn: domain.Turn{Index: 1}},
		domain.UserText{Text: "and the test"},
		domain.TurnRecorded{Turn: domain.Turn{Index: 2}},
	}
	for _, entry := range entries {
		if err := store.Append("held", entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Append("free", domain.AgentReply{Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "free.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := logFile.WriteString("not json\n"); err != nil {
		t.Fatal(err)
	}
	logFile.Close()
	release, err := store.Lock("held")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	freeRelease, err := store.Lock("free")
	if err != nil {
		t.Fatal(err)
	}
	if err := freeRelease(); err != nil {
		t.Fatal(err)
	}

	sessions, err := store.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.SessionSummary{}
	for _, summary := range sessions {
		summary.LastUsed = time.Time{}
		byID[summary.ID] = summary
	}
	want := map[string]domain.SessionSummary{
		"held": {ID: "held", FirstMessage: "fix the bug", Turns: 2, InUse: true, AgentDir: "/work/api"},
		"free": {ID: "free"},
	}
	if !reflect.DeepEqual(byID, want) {
		t.Errorf("got %+v, want %+v", byID, want)
	}
	if _, err := store.Lock("free"); err != nil {
		t.Errorf("listing left free locked: %v", err)
	}
}

func idsOf(sessions []domain.SessionSummary) []string {
	var ids []string
	for _, summary := range sessions {
		ids = append(ids, summary.ID)
	}
	return ids
}

func TestConversationStoreLockIsExclusive(t *testing.T) {
	store := NewConversationStore(t.TempDir(), nil)
	release, err := store.Lock("session-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Lock("session-1"); !errors.Is(err, domain.ErrSessionInUse) {
		t.Fatalf("second lock: got %v, want ErrSessionInUse", err)
	}
	otherRelease, err := store.Lock("session-2")
	if err != nil {
		t.Fatalf("other session: %v", err)
	}
	if err := otherRelease(); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	relockRelease, err := store.Lock("session-1")
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	if err := relockRelease(); err != nil {
		t.Fatal(err)
	}
}

func TestConversationStoreRejectsInvalidSessionIDs(t *testing.T) {
	store := NewConversationStore(t.TempDir(), nil)
	for _, sessionID := range []string{"../x", "", "a/b", "a.b"} {
		if _, err := store.Lock(sessionID); !errors.Is(err, domain.ErrInvalidSessionID) {
			t.Errorf("Lock(%q): got %v", sessionID, err)
		}
		if _, err := store.Load(sessionID); !errors.Is(err, domain.ErrInvalidSessionID) {
			t.Errorf("Load(%q): got %v", sessionID, err)
		}
		if err := store.Append(sessionID, domain.AgentReply{}); !errors.Is(err, domain.ErrInvalidSessionID) {
			t.Errorf("Append(%q): got %v", sessionID, err)
		}
	}
}

func TestConversationStoreRejectsUnknownEntryType(t *testing.T) {
	store := NewConversationStore(t.TempDir(), nil)
	if err := store.Append("session-1", nil); err == nil {
		t.Error("appending a nil entry succeeded")
	}
}

func writeLog(t *testing.T, dir string, lines ...string) {
	t.Helper()
	sessionDir := dir
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := strings.Join(lines, "\n")
	if err := os.WriteFile(filepath.Join(sessionDir, "session-1.jsonl"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConversationStoreLoadsLogsWithoutToolDetailsAndStats(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir,
		`{"kind":"tool_called","entry":{"ID":"t1","Name":"Bash","Input":{"command":"ls"},"ParentToolUseID":""}}`,
		`{"kind":"tool_finished","entry":{"ToolUseID":"t1","IsError":false,"Output":"a","Truncated":false}}`,
		`{"kind":"turn_recorded","entry":{"Turn":{"Index":1,"Status":0,"Result":"","CostUSD":0,"Duration":0,"Before":{},"After":{}}}}`,
		`{"kind":"changes_between_turns","entry":{"AfterTurn":1,"From":{"api":"a"},"To":{"api":"b"}}}`,
		"")
	loaded, err := NewConversationStore(dir, nil).Load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.ChatEntry{
		domain.ToolCalled{ID: "t1", Name: "Bash", Input: map[string]any{"command": "ls"}, Action: domain.ToolAction{Kind: domain.ToolOther}},
		domain.ToolFinished{ToolUseID: "t1", Output: "a"},
		domain.TurnRecorded{Turn: domain.Turn{Index: 1, Before: domain.SnapshotSet{}}},
	}
	if !reflect.DeepEqual(loaded, want) {
		t.Errorf("got %#v\nwant %#v", loaded, want)
	}
}

func TestConversationStoreDescribesToolCallsOfOldLogs(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir,
		`{"kind":"tool_called","entry":{"ID":"t1","Name":"Bash","Input":{"command":"ls"},"ParentToolUseID":""}}`,
		`{"kind":"tool_finished","entry":{"ToolUseID":"t1","IsError":true,"Output":"x","Bash":{"Stdout":"","Stderr":"","Interrupted":false,"ExitCode":2}}}`,
		`{"kind":"tool_called","entry":{"ID":"t2","Name":"Read","Input":{},"Action":{"Kind":"read","Path":"/w/a.go"}}}`,
		"")
	var described []string
	describe := func(toolName string, input map[string]any) domain.ToolAction {
		described = append(described, toolName)
		return domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: input["command"].(string)}}
	}
	loaded, err := NewConversationStore(dir, describe).Load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.ChatEntry{
		domain.ToolCalled{ID: "t1", Name: "Bash", Input: map[string]any{"command": "ls"},
			Action: domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "ls"}}},
		domain.ToolFinished{ToolUseID: "t1", IsError: true, Output: "x", Command: &domain.CommandOutput{ExitCode: 2}},
		domain.ToolCalled{ID: "t2", Name: "Read", Input: map[string]any{}, Action: domain.ToolAction{Kind: domain.ToolRead, Path: "/w/a.go"}},
	}
	if !reflect.DeepEqual(loaded, want) {
		t.Errorf("got %#v\nwant %#v", loaded, want)
	}
	if len(described) != 1 {
		t.Errorf("described %v; a logged action must be kept", described)
	}
}

func TestConversationStoreLoadTolerance(t *testing.T) {
	reply := `{"kind":"agent_reply","entry":{"Text":"hi"}}`
	want := []domain.ChatEntry{domain.AgentReply{Text: "hi"}}

	t.Run("unknown kind skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeLog(t, dir, `{"kind":"from_the_future","entry":{"X":1}}`, reply, "")
		loaded, err := NewConversationStore(dir, nil).Load("session-1")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(loaded, want) {
			t.Errorf("got %#v", loaded)
		}
	})

	t.Run("truncated last line skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeLog(t, dir, reply, `{"kind":"agent_reply","entry":{"Te`)
		loaded, err := NewConversationStore(dir, nil).Load("session-1")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(loaded, want) {
			t.Errorf("got %#v", loaded)
		}
	})

	t.Run("long line read", func(t *testing.T) {
		dir := t.TempDir()
		longText := strings.Repeat("x", 200_000)
		writeLog(t, dir, `{"kind":"agent_reply","entry":{"Text":"`+longText+`"}}`, "")
		loaded, err := NewConversationStore(dir, nil).Load("session-1")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(loaded, []domain.ChatEntry{domain.AgentReply{Text: longText}}) {
			t.Error("long line did not round-trip")
		}
	})

	t.Run("append after torn line drops it", func(t *testing.T) {
		for _, tornLine := range []string{`{"kind":"agent_reply","entry":{"Te`, strings.Repeat("y", 10_000)} {
			dir := t.TempDir()
			writeLog(t, dir, reply, reply, tornLine)
			store := NewConversationStore(dir, nil)
			if err := store.Append("session-1", domain.AgentReply{Text: "after crash"}); err != nil {
				t.Fatal(err)
			}
			loaded, err := store.Load("session-1")
			if err != nil {
				t.Fatal(err)
			}
			wantAfterCrash := []domain.ChatEntry{want[0], want[0], domain.AgentReply{Text: "after crash"}}
			if !reflect.DeepEqual(loaded, wantAfterCrash) {
				t.Errorf("got %#v", loaded)
			}
		}
	})

	t.Run("append after torn first line", func(t *testing.T) {
		dir := t.TempDir()
		writeLog(t, dir, `{"kind":"agent_re`)
		store := NewConversationStore(dir, nil)
		if err := store.Append("session-1", domain.AgentReply{Text: "hi"}); err != nil {
			t.Fatal(err)
		}
		loaded, err := store.Load("session-1")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(loaded, want) {
			t.Errorf("got %#v", loaded)
		}
	})

	t.Run("corrupt middle line errors", func(t *testing.T) {
		dir := t.TempDir()
		writeLog(t, dir, reply, `not json`, reply, "")
		_, err := NewConversationStore(dir, nil).Load("session-1")
		if err == nil || !strings.Contains(err.Error(), ":2:") {
			t.Errorf("got %v, want an error naming line 2", err)
		}
	})
}

func TestConversationStoreSessionsArePerWorkspace(t *testing.T) {
	stateDir := t.TempDir()
	firstLayout := Layout{Root: "/work/first", StateDir: stateDir}
	secondLayout := Layout{Root: "/work/second", StateDir: stateDir}
	if firstLayout.SessionsDir() == secondLayout.SessionsDir() {
		t.Fatalf("both workspaces use %s", firstLayout.SessionsDir())
	}
	firstStore := NewConversationStore(firstLayout.SessionsDir(), nil)
	secondStore := NewConversationStore(secondLayout.SessionsDir(), nil)
	if err := firstStore.Append("first-session", domain.AgentReply{Text: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := secondStore.Append("second-session", domain.AgentReply{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "sessions", "flat-session.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for store, want := range map[*ConversationStore][]string{
		firstStore:  {"first-session"},
		secondStore: {"second-session"},
	} {
		sessions, err := store.Sessions()
		if err != nil {
			t.Fatal(err)
		}
		if got := idsOf(sessions); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}
