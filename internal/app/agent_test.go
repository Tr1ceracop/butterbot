package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/claudecode"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/localprocess"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// The end-to-end tests talk to the claude on PATH with its own login and
// cost a few tokens; set BUTTERBOT_CLAUDE_E2E=1 to run them.
func requireClaudeE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("BUTTERBOT_CLAUDE_E2E") != "1" {
		t.Skip("BUTTERBOT_CLAUDE_E2E not set")
	}
}

func TestClaudeSessionEndToEnd(t *testing.T) {
	requireClaudeE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	root := newRepo(t, filepath.Join(resolvedTempDir(t), "repo"), map[string]string{"README.md": "e2e\n"})
	launcher := claudecode.NewLauncher(localprocess.Spawner{}, nil, nil)
	session, err := launcher.Launch(ctx, root, domain.AgentLaunch{
		// The user's settings may default to a mode that would let the Bash
		// call below run without asking.
		ExtraArgs: []string{"--model", "haiku", "--permission-mode", "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	if err := session.Send(ctx, "Reply with just: pong"); err != nil {
		t.Fatal(err)
	}
	var reply strings.Builder
	var sessionID string
	awaitTurn(t, session, func(event domain.AgentEvent) {
		switch event := event.(type) {
		case domain.SessionStarted:
			sessionID = event.SessionID
		case domain.AgentText:
			reply.WriteString(event.Text)
		}
	})
	if sessionID == "" || !strings.Contains(strings.ToLower(reply.String()), "pong") {
		t.Errorf("session %q, reply %q", sessionID, reply.String())
	}

	denied := filepath.Join(root, "denied.txt")
	if err := session.Send(ctx, "Use the Bash tool to run exactly: touch "+denied+" . Then say whether it worked."); err != nil {
		t.Fatal(err)
	}
	var asked bool
	awaitTurn(t, session, func(event domain.AgentEvent) {
		if request, ok := event.(domain.PermissionRequested); ok {
			asked = true
			if err := session.AnswerPermission(ctx, request.RequestID, domain.PermissionDecision{Reason: "denied by the test"}); err != nil {
				t.Error(err)
			}
		}
	})
	if !asked {
		t.Error("no permission request for Bash")
	}
	if _, err := os.Stat(denied); err == nil {
		t.Error("the denied command ran")
	}
}

func awaitTurn(t *testing.T, session port.AgentSession, handle func(domain.AgentEvent)) {
	t.Helper()
	for event := range session.Events() {
		handle(event)
		switch event := event.(type) {
		case domain.TurnEnded:
			if event.Status != domain.TurnSucceeded {
				t.Errorf("turn failed: %q", event.Result)
			}
			return
		case domain.AgentWarning:
			t.Logf("agent stderr: %s", event.Text)
		case domain.AgentExited:
			t.Fatalf("agent exited mid-turn: %v", event.Err)
		}
	}
	t.Fatal("events closed mid-turn")
}

// Drives the whole chat use case against real Claude in a temp repo,
// through the same wiring as the binary.
func TestChatEndToEnd(t *testing.T) {
	requireClaudeE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	home := resolvedTempDir(t)
	root := newRepo(t, filepath.Join(home, "repo"), map[string]string{"README.md": "e2e\n"})
	layout, err := fsstate.Locate(ctx, fsstate.LayoutOptions{WorkingDir: root, Home: home})
	if err != nil || layout.Root != root {
		t.Fatalf("layout %+v, %v", layout, err)
	}
	if err := layout.Ensure(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "butterbot-chat-e2e.txt")
	repoName := filepath.Base(root)

	chat, err := newChat(layout, claudecode.NewLauncher(localprocess.Spawner{}, nil, nil)).Open(ctx, port.ChatOptions{New: true, AgentArgs: []string{"--model", "haiku"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "Use the Write tool to create "+target+" containing exactly the line: hello from butterbot. "+
		"Then use the Bash tool to run exactly: cat "+target+" . Then reply: done"); err != nil {
		t.Fatal(err)
	}
	var sessionID string
	var turn domain.Turn
	var toolResults []domain.ToolFinished
	calledKinds := map[domain.ToolKind]bool{}
	var toolCalls []domain.ToolCalled
	for turn.Index == 0 {
		update, open := <-chat.Updates()
		if !open {
			t.Fatal("chat stopped mid-turn")
		}
		switch update := update.(type) {
		case domain.SessionBound:
			sessionID = update.SessionID
		case domain.PermissionAsked:
			if err := chat.AnswerPermission(ctx, update.Request.RequestID, domain.PermissionDecision{Allow: true}); err != nil {
				t.Fatal(err)
			}
		case domain.EntryAdded:
			switch entry := update.Entry.(type) {
			case domain.TurnRecorded:
				turn = entry.Turn
			case domain.ToolFinished:
				toolResults = append(toolResults, entry)
			case domain.ToolCalled:
				calledKinds[entry.Action.Kind] = true
				toolCalls = append(toolCalls, entry)
			}
		case domain.ChatWarning:
			t.Logf("warning: %s", update.Text)
		}
	}
	if turn.Status != domain.TurnSucceeded || len(turn.Before) != 1 {
		t.Errorf("turn %+v", turn)
	}
	if turn.Stats == nil || *turn.Stats != (domain.TurnStats{FilesChanged: 1, LinesAdded: 1}) {
		t.Errorf("turn stats %+v", turn.Stats)
	}
	var wrote, ran bool
	for _, result := range toolResults {
		if result.Edit != nil && result.Edit.Created && result.Edit.Path == target {
			wrote = true
		}
		if result.Command != nil && strings.Contains(result.Command.Stdout, "hello from butterbot") && result.Duration() > 0 {
			ran = true
		}
	}
	if !wrote || !ran {
		t.Errorf("tool results without a created file or a timed command's stdout: %+v", toolResults)
	}
	if !calledKinds[domain.ToolWrite] || !calledKinds[domain.ToolCommand] {
		t.Errorf("called kinds %v", calledKinds)
	}
	rendered, err := chat.RenderDiff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: turn.Index}, port.DiffTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rendered) != 1 {
		t.Fatalf("turn diff %+v", rendered)
	}
	files := rendered[0].Files
	if len(files) != 1 || files[0].Repo != repoName || files[0].Path() != "butterbot-chat-e2e.txt" || files[0].Status != domain.FileAdded {
		t.Errorf("turn diff %+v", files)
	}
	if writeCall := writeCallID(toolCalls); writeCall == "" {
		t.Error("no write call")
	} else if callFiles, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: writeCall}); err != nil || len(callFiles) != 1 {
		t.Errorf("write call diff %+v, %v", callFiles, err)
	}

	comment, err := domain.NewReviewComment(files[0], turn.Index, rendered[0].Snapshot, 0, 0, "What does this line say? Reply with only its text, nothing else.")
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.SendReview(ctx, []domain.ReviewComment{comment}, ""); err != nil {
		t.Fatal(err)
	}
	var reply strings.Builder
	for recorded := false; !recorded; {
		update, open := <-chat.Updates()
		if !open {
			t.Fatal("chat stopped mid-turn")
		}
		if added, ok := update.(domain.EntryAdded); ok {
			switch entry := added.Entry.(type) {
			case domain.AgentReply:
				reply.WriteString(entry.Text)
			case domain.TurnRecorded:
				recorded = true
			}
		}
	}
	if !strings.Contains(reply.String(), "hello from butterbot") {
		t.Errorf("reply to the review comment: %q", reply.String())
	}
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := fsstate.NewConversationStore(layout.SessionsDir(), nil).Load(sessionID)
	if err != nil || len(domain.TurnsOf(entries)) != 2 {
		t.Errorf("logged %d entries, turns %v, err %v", len(entries), domain.TurnsOf(entries), err)
	}

	resumed, err := newChat(layout, claudecode.NewLauncher(localprocess.Spawner{}, nil, nil)).Open(ctx, port.ChatOptions{AgentArgs: []string{"--model", "haiku"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Turns()) != 2 {
		t.Errorf("resumed with %d turns, want 2", len(resumed.Turns()))
	}
	if err := resumed.Close(); err != nil {
		t.Error(err)
	}
}

func writeCallID(calls []domain.ToolCalled) string {
	for _, call := range calls {
		if call.Action.Kind == domain.ToolWrite && call.Before != nil {
			return call.ID
		}
	}
	return ""
}
