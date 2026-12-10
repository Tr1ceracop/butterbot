package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/claudecode"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/localprocess"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// Real Claude answers a review comment through the review MCP server, and
// the answer lands in the comment's thread.
func TestReviewThreadEndToEnd(t *testing.T) {
	requireClaudeE2E(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	home := resolvedTempDir(t)
	root := newRepo(t, filepath.Join(home, "repo"), map[string]string{"main.go": "package main\n\nconst answer = 42\n"})
	layout, err := fsstate.Locate(ctx, fsstate.LayoutOptions{WorkingDir: root, Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := layout.Ensure(); err != nil {
		t.Fatal(err)
	}
	chat, err := newChat(layout, claudecode.NewLauncher(localprocess.Spawner{}, nil, nil)).Open(ctx, port.ChatOptions{AgentArgs: []string{"--model", "haiku"}})
	if err != nil {
		t.Fatal(err)
	}
	file := domain.FileDiff{Repo: filepath.Base(root), NewPath: "main.go", Hunks: []domain.Hunk{{NewStart: 3, NewLines: 1,
		Lines: []domain.DiffLine{{Kind: domain.LineAdded, NewNo: 3, Text: "const answer = 42"}}}}}
	comment, err := domain.NewReviewComment(file, 0, "", 0, 0, "Is 42 a sensible value here? Answer in one short sentence, without changing any file.")
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.SendReview(ctx, []domain.ReviewComment{comment}, ""); err != nil {
		t.Fatal(err)
	}
	var replied *domain.ThreadReplied
	for recorded := false; !recorded; {
		update, open := <-chat.Updates()
		if !open {
			t.Fatal("chat stopped mid-turn")
		}
		switch update := update.(type) {
		case domain.PermissionAsked:
			if err := chat.AnswerPermission(ctx, update.Request.RequestID, domain.PermissionDecision{Allow: true}); err != nil {
				t.Fatal(err)
			}
		case domain.EntryAdded:
			switch entry := update.Entry.(type) {
			case domain.ThreadReplied:
				replied = &entry
			case domain.TurnRecorded:
				recorded = true
			}
		case domain.ChatWarning:
			t.Logf("warning: %s", update.Text)
		}
	}
	if replied == nil || replied.ThreadID != "c1" || replied.FromChat || replied.ToolUseID == "" {
		t.Fatalf("reply %+v, want one through reply_to_comment in thread c1", replied)
	}
	threads := chat.Threads()
	if len(threads) != 1 || !threads[0].Answered() {
		t.Errorf("threads %+v", threads)
	}
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
}
