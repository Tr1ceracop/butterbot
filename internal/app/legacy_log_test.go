package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// A log written before tool calls carried actions resumes with the actions
// Claude Code's adapter reads from the logged names and inputs.
func TestResumedOldLogGetsToolActions(t *testing.T) {
	isolateGitConfig(t)
	root := filepath.Join(resolvedTempDir(t), "repo")
	newRepo(t, root, map[string]string{"readme.txt": "x\n"})
	layout := fsstate.Layout{Root: root, StateDir: filepath.Join(resolvedTempDir(t), "state")}
	if err := layout.Ensure(); err != nil {
		t.Fatal(err)
	}
	oldLog := `{"kind":"tool_called","entry":{"ID":"t1","Name":"Bash","Input":{"command":"go test ./..."},"ParentToolUseID":"","At":"2026-11-14T09:30:01Z"}}
{"kind":"tool_finished","entry":{"ToolUseID":"t1","IsError":true,"Output":"Exit code 1\nFAIL","Bash":{"Stdout":"","Stderr":"","Interrupted":false,"ExitCode":1},"NotRun":"","Truncated":false}}
{"kind":"tool_called","entry":{"ID":"t2","Name":"mcp__atlassian__getJiraIssue","Input":{"issueKey":"X-1"},"ParentToolUseID":""}}
`
	if err := os.MkdirAll(layout.SessionsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layout.SessionsDir(), "old-session.jsonl"), []byte(oldLog), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := &launchRecorder{}
	chat, err := newChat(layout, launcher).Open(context.Background(), port.ChatOptions{SessionID: "old-session"})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	if launcher.launch.ResumeSessionID != "old-session" {
		t.Fatalf("launch %+v", launcher.launch)
	}
	history := chat.History()
	if len(history) != 3 {
		t.Fatalf("history %#v", history)
	}
	command := history[0].(domain.ToolCalled).Action
	if want := (domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "go test ./..."}}); !reflect.DeepEqual(command, want) {
		t.Errorf("command action %+v", command)
	}
	if finished := history[1].(domain.ToolFinished); finished.Command == nil || finished.Command.ExitCode != 1 {
		t.Errorf("finished %+v", finished)
	}
	if mcp := history[2].(domain.ToolCalled).Action; mcp.Kind != domain.ToolMCP || mcp.MCP == nil || mcp.MCP.Server != "atlassian" {
		t.Errorf("mcp action %+v", mcp)
	}
}
