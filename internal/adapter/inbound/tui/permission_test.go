package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// renderPreviews runs cmd and feeds the rendered changes back.
func renderPreviews(t *testing.T, chatModel model, cmd tea.Cmd) model {
	t.Helper()
	pending := []tea.Cmd{cmd}
	for len(pending) > 0 {
		next := pending[0]
		pending = pending[1:]
		if next == nil {
			continue
		}
		switch msg := next().(type) {
		case tea.BatchMsg:
			pending = append(pending, msg...)
		case changeRenderedMsg:
			updated, followUp := chatModel.Update(msg)
			chatModel = updated.(model)
			pending = append(pending, followUp)
		}
	}
	return chatModel
}

func askPermission(chatModel model, request domain.PermissionRequested) (model, tea.Cmd) {
	updated, cmd := chatModel.Update(updateMsg{update: domain.PermissionAsked{Request: request}})
	return updated.(model), cmd
}

var editRequest = domain.PermissionRequested{
	RequestID: "p1", Tool: "Edit",
	Input: map[string]any{"file_path": "/work/api/a.go", "old_string": "teh", "new_string": "the"},
}

func TestEditPermissionGoesThroughTheDiffFilter(t *testing.T) {
	chat := &fakeChat{rendered: domain.RenderedDiff{Rows: []domain.DiffRow{
		{Kind: domain.RowFileHeader, Plain: "diff --git a/api/a.go b/api/a.go"},
		{Kind: domain.RowHunkHeader, Plain: "@@ -1 +1 @@", Colored: "\x1b[34m@@ -1 +1 @@\x1b[0m"},
		{Kind: domain.RowLine, Plain: "-teh", Colored: "\x1b[31m-teh\x1b[0K\x1b[0m"},
		{Kind: domain.RowLine, Plain: "+the", Colored: "\x1b[32m+the\x1b[0m"},
	}}}
	chatModel, cmd := askPermission(newTestModel(chat), editRequest)
	assertContains(t, plainView(chatModel), "Allow Edit?", "api/a.go", "- teh", "+ the")
	if len(chat.changes) != 0 {
		t.Fatal("rendered on the UI loop")
	}

	chatModel = renderPreviews(t, chatModel, cmd)
	want := domain.FileChange{Path: "api/a.go", Before: "teh\n", After: "the\n"}
	if len(chat.changes) != 1 || chat.changes[0] != want {
		t.Fatalf("changes %+v", chat.changes)
	}
	view := plainView(chatModel)
	assertContains(t, view, "api/a.go", "@@ -1 +1 @@", "-teh", "+the")
	if strings.Contains(view, "diff --git") || strings.Contains(view, "- teh") {
		t.Errorf("view:\n%s", view)
	}
	if !strings.Contains(chatModel.View().Content, "\x1b[32m+the") {
		t.Error("preview is not the coloured one")
	}
	assertFits(t, chatModel, 80)

	updated, cmd := chatModel.Update(updateMsg{update: domain.ReplyStreamed{Text: "x"}})
	if renderPreviews(t, updated.(model), cmd); len(chat.changes) != 1 {
		t.Error("rendered twice")
	}
}

func TestPermissionPreviewFallsBackToPlainLines(t *testing.T) {
	chat := &fakeChat{renderErr: errors.New("delta: boom")}
	chatModel, cmd := askPermission(newTestModel(chat), editRequest)
	chatModel = renderPreviews(t, chatModel, cmd)
	assertContains(t, plainView(chatModel), "diff filter: delta: boom", "- teh", "+ the")
}

func TestPermissionPreviewIsCapped(t *testing.T) {
	var content strings.Builder
	for index := range 30 {
		fmt.Fprintf(&content, "line %d\n", index)
	}
	chat := &fakeChat{}
	chatModel, _ := askPermission(newTestModel(chat), domain.PermissionRequested{
		RequestID: "p1", Tool: "Write", Input: map[string]any{"file_path": "/work/notes.txt", "content": content.String()},
	})
	view := plainView(chatModel)
	assertContains(t, view, "notes.txt", "+ line 0", "+ line 9", "… 20 more lines")
	if strings.Contains(view, "+ line 10") {
		t.Errorf("not capped:\n%s", view)
	}
	if prompt := chatModel.permissionView(); strings.Count(prompt, "\n")+1 != permissionMaxLines+4 {
		t.Errorf("prompt has %d lines", strings.Count(prompt, "\n")+1)
	}
}

func TestMultiEditPermissionPreview(t *testing.T) {
	chat := &fakeChat{}
	chatModel, cmd := askPermission(newTestModel(chat), domain.PermissionRequested{
		RequestID: "p1", Tool: "MultiEdit", Input: map[string]any{"file_path": "/work/a.go", "edits": []any{
			map[string]any{"old_string": "one", "new_string": "1"},
			map[string]any{"old_string": "two\n", "new_string": "2\n"},
		}},
	})
	renderPreviews(t, chatModel, cmd)
	want := domain.FileChange{Path: "a.go", Before: "one\ntwo\n", After: "1\n2\n"}
	if len(chat.changes) != 1 || chat.changes[0] != want {
		t.Errorf("changes %+v", chat.changes)
	}
}
