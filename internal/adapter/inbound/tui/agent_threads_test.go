package tui

import (
	"fmt"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// threadsChat has turns 1 and 2, the second changing x.go, and all of the
// agent's changes: x.go and y.go.
func threadsChat() *fakeChat {
	chat := changesChat()
	chat.callDiffs = map[port.DiffScope][]domain.RenderedDiff{
		{Kind: port.ScopeAgent}: {renderedOf("all", xGo, yGo)},
	}
	return chat
}

func commentOnTurn2(id, body string) domain.ReviewComment {
	return domain.ReviewComment{ID: id, Repo: "api", Path: "x.go", Turn: 2, Body: body,
		Excerpt: []domain.DiffLine{addedLine(2, "new"), addedLine(3, "more")}}
}

func TestThreadCardsOpenTheirThreads(t *testing.T) {
	chat := threadsChat()
	chatModel := sessionModel(chat, 160)
	comment := commentOnTurn2("c1", "explain these lines")
	chatModel = apply(chatModel,
		domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}},
		domain.EntryAdded{Entry: called("t1", "mcp__butterbot__reply_to_comment", map[string]any{"id": "c1"}).(domain.EntryAdded).Entry},
		domain.EntryAdded{Entry: domain.ThreadReplied{ThreadID: "c1", Body: "They count.\nMore."}},
		domain.EntryAdded{Entry: domain.ThreadOpened{ThreadID: "a1", Repo: "api", Path: "y.go", FirstLine: 1, LastLine: 1, Body: "Check the greeting."}},
		domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{{ReplyTo: "c1", Repo: "api", Path: "x.go", Body: "ok"}}}},
		domain.EntryAdded{Entry: domain.ThreadResolved{ThreadID: "c1"}},
	)
	view := plainView(chatModel)
	assertInOrder(t, view,
		"● c1 api/x.go:2-3 · explain these lines",
		"↳ agent → c1 api/x.go:2-3 · They count.",
		"◆ agent opened a1 api/y.go:1 · Check the greeting.",
		"↳ you → c1 api/x.go:2-3 · ok",
		"✓ agent resolved c1 api/x.go:2-3")
	if strings.Contains(view, "reply_to_comment") || strings.Contains(view, "More.") {
		t.Errorf("review tool call or the reply's rest in the chat:\n%s", view)
	}

	chatModel = clickOn(t, chatModel, "↳ agent → c1", 0)
	if !chatModel.paneHasKeys() || chatModel.pane.tab != changesTab || chatModel.shownTurn() != 2 || !chatModel.diffPane.linesFocused {
		t.Fatalf("pane %+v, scope %+v", chatModel.pane, chatModel.diffPane.scope)
	}
	if row := chatModel.shownRows()[chatModel.diffPane.cursor]; row.Plain != "+more" {
		t.Errorf("cursor on %q, want the thread's last line", row.Plain)
	}
	assertContains(t, plainView(chatModel), "✓ resolved · c1")

	chatModel = pressAndRun(t, chatModel, escKey, escKey)
	chatModel = clickOn(t, chatModel, "◆ agent opened a1", 0)
	if chatModel.diffPane.scope.kind != port.ScopeTurn || chatModel.diffPane.selectedPath != "y.go" {
		t.Fatalf("scope %+v, file %s", chatModel.diffPane.scope, chatModel.diffPane.selectedPath)
	}
	view = plainView(chatModel)
	assertInOrder(t, view, "▐+hello", "┄┄┄", "agent · a1 · L1", "Check the greeting.")
	assertContains(t, view, "R reply")
}

func TestChangesTabRepliesInTheCursorsThread(t *testing.T) {
	chat := threadsChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), enterKey)
	chatModel = apply(chatModel,
		domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{commentOnTurn2("c1", "why?")}}},
		domain.EntryAdded{Entry: domain.ThreadReplied{ThreadID: "c1", Body: "Because.", FromChat: true}},
	)
	chatModel = pressAndRun(t, chatModel, letter('G'))
	if strings.Contains(plainView(chatModel), "┄┄┄") {
		t.Error("thread strip on a line without a thread")
	}
	chatModel = pressAndRun(t, chatModel, letter('g'), letter('j'), letter('j'), letter('j'))
	view := plainView(chatModel)
	assertInOrder(t, view, "┄┄┄", "you · c1", "why?", "agent · from the chat", "Because.")
	if line := lineWith(t, chatModel.View().Content, "+new"); !strings.Contains(line, cursorBackground) {
		t.Errorf("cursor's line not highlighted: %q", line)
	}
	if line := lineWith(t, chatModel.View().Content, "+more"); strings.Contains(line, cursorBackground) {
		t.Errorf("thread line off the cursor: %q, want only its marker", line)
	}
	if strings.Contains(plainView(chatModel), "›") {
		t.Error("cursor glyph still drawn")
	}

	chatModel = pressAndRun(t, chatModel, letter('R'))
	assertContains(t, plainView(chatModel), "reply to c1")
	chatModel = typeText(t, chatModel, "thanks")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if len(chat.threadReplies) != 1 || chat.threadReplies[0] != "c1: thanks" {
		t.Fatalf("replies %q", chat.threadReplies)
	}
	assertInOrder(t, plainView(chatModel), "Because.", "you · queued", "thanks")
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{{ReplyTo: "c1", Repo: "api", Path: "x.go", Body: "thanks"}}}})
	if view := plainView(chatModel); strings.Contains(view, "queued") || strings.Count(view, "thanks") != 2 {
		t.Errorf("logged reply still queued or shown twice:\n%s", view)
	}
}

func TestCitationsOpenTheirLine(t *testing.T) {
	chat := threadsChat()
	chatModel := sessionModel(chat, 160)
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.AgentReply{Text: "The greeting is in api/y.go:1 and the rest in api/x.go:12."}})
	if !strings.Contains(chatModel.View().Content, "\x1b[4m") {
		t.Error("citations not underlined")
	}
	chatModel = clickOn(t, chatModel, "api/x.go:12", 0)
	if chatModel.pane.tab != changesTab || chatModel.shownTurn() != 2 || chatModel.diffPane.selectedPath != "x.go" {
		t.Fatalf("pane %+v, scope %+v, file %s", chatModel.pane, chatModel.diffPane.scope, chatModel.diffPane.selectedPath)
	}
	if row := chatModel.shownRows()[chatModel.diffPane.cursor]; row.Plain != "+b" {
		t.Errorf("cursor on %q", row.Plain)
	}

	chatModel = pressAndRun(t, chatModel, escKey, escKey)
	chatModel = clickOn(t, chatModel, "api/y.go:1", 0)
	if chatModel.diffPane.scope.kind != port.ScopeTurn || chatModel.diffPane.selectedPath != "y.go" {
		t.Fatalf("scope %+v, file %s", chatModel.diffPane.scope, chatModel.diffPane.selectedPath)
	}

	chatModel = pressAndRun(t, chatModel, escKey, escKey)
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.AgentReply{Text: "See /elsewhere/z.go:3."}})
	chatModel = clickOn(t, chatModel, "/elsewhere/z.go:3", 0)
	if chatModel.notice != "/elsewhere/z.go is in no repo of the workspace" {
		t.Errorf("notice %q", chatModel.notice)
	}
}

func TestCitationAtFindsTheClickedOne(t *testing.T) {
	line := "see a.go:3 and dir/b.ts:10-12."
	for _, testCase := range []struct {
		column int
		want   citation
		found  bool
	}{
		{4, citation{path: "a.go", line: 3}, true},
		{20, citation{path: "dir/b.ts", line: 10}, true},
		{12, citation{}, false},
	} {
		got, found := citationAt(line, testCase.column)
		if found != testCase.found || got != testCase.want {
			t.Errorf("column %d: %+v %v", testCase.column, got, found)
		}
	}
}

func TestCardOfAReviewCommentOpensTheReviewPage(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey, letter(']'), letter(']'), letter('l'), letter('c'))
	chatModel = typeText(t, chatModel, "why here?")
	chatModel = pressAndRun(t, chatModel, enterKey)
	comment := chat.reviews[0][0]
	comment.ID = "c1"
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}},
		domain.EntryAdded{Entry: domain.ThreadReplied{ThreadID: "c1", Body: "It moved."}})
	chatModel = pressAndRun(t, chatModel, escKey, escKey, escKey)
	if chatModel.reviewPage.open {
		t.Fatal("review page still open")
	}

	chatModel = clickOn(t, chatModel, "↳ agent → c1", 0)
	page := chatModel.reviewPage
	if !page.open || page.commit != secondSHA || page.path != "x.go" || !page.diffFocused || page.tab != reviewChangesTab {
		t.Fatalf("page open %v on %q %q, focused %v, tab %v", page.open, page.commit, page.path, page.diffFocused, page.tab)
	}
	rows, file := page.shownRows()
	if line := file.Hunks[rows[page.cursor].Hunk].Lines[rows[page.cursor].Line]; line.Text != "old" {
		t.Errorf("cursor on %+v", line)
	}
	assertInOrder(t, plainView(chatModel), "-old", "you · c1", "why here?", "agent", "It moved.", "+new")
}

func TestWaitingForTheAgentSpinsWhileItWorks(t *testing.T) {
	chat := threadsChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), enterKey)
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{commentOnTurn2("c1", "why?")}}})
	chatModel = pressAndRun(t, chatModel, letter('g'), letter('j'), letter('j'), letter('j'))
	frame := chatModel.spinner.View()
	if line := lineWith(t, plainView(chatModel), "waiting for the agent"); strings.Contains(line, stripANSI(frame)) {
		t.Errorf("spinner while the agent is idle: %q", line)
	}
	chatModel = apply(chatModel, domain.TurnStarted{Index: 3})
	if line := lineWith(t, plainView(chatModel), "waiting for the agent"); !strings.Contains(line, stripANSI(frame)+" waiting for the agent…") {
		t.Errorf("no spinner while the agent works: %q", line)
	}
}

func TestReviewPageExpandsAThreadUnderTheCursor(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey, letter('v'), letter('j'), letter('c'))
	chatModel = typeText(t, chatModel, "why?")
	chatModel = pressAndRun(t, chatModel, enterKey)
	comment := chat.reviews[0][0]
	comment.ID = "c1"
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}},
		domain.EntryAdded{Entry: domain.ThreadReplied{ThreadID: "c1", Body: "Because of the API."}})
	assertInOrder(t, plainView(chatModel), "+new", "you · c1", "Because of the API.", "+more")

	chatModel = pressAndRun(t, chatModel, letter('j'))
	view := plainView(chatModel)
	if strings.Contains(view, "Because of the API.") {
		t.Errorf("thread expanded with the cursor off its lines:\n%s", view)
	}
	assertContains(t, lineWith(t, view, "+new"), "▐+new")
	if line := lineWith(t, chatModel.View().Content, "+more"); !strings.Contains(line, cursorBackground) {
		t.Errorf("cursor's line not highlighted: %q", line)
	}

	chatModel = pressAndRun(t, chatModel, letter('k'), letter('k'))
	assertInOrder(t, plainView(chatModel), "-old", "+new", "you · c1", "Because of the API.", "+more")
	chatModel = pressAndRun(t, chatModel, letter('s'))
	assertContains(t, plainView(chatModel), "Because of the API.")
	chatModel = pressAndRun(t, chatModel, escKey)
	if strings.Contains(plainView(chatModel), "Because of the API.") {
		t.Error("thread expanded with the file list focused")
	}
}

func TestReviewThreadPaneScrollsTheCursorsThreads(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey, letter('v'), letter('j'), letter('c'))
	chatModel = typeText(t, chatModel, "why?")
	chatModel = pressAndRun(t, chatModel, enterKey)
	comment := chat.reviews[0][0]
	comment.ID = "c1"
	var answer []string
	for index := 1; index <= 60; index++ {
		answer = append(answer, fmt.Sprintf("reason %d", index))
	}
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}},
		domain.EntryAdded{Entry: domain.ThreadReplied{ThreadID: "c1", Body: strings.Join(answer, "\n\n")}})

	chatModel = pressAndRun(t, chatModel, enterKey)
	view := plainView(chatModel)
	assertInOrder(t, view, "Threads · x.go:2", "you · c1", "why?", "reason 1")
	assertContains(t, view, "+more")
	if strings.Contains(view, "All changes") || strings.Contains(view, "reason 60") {
		t.Fatalf("sidebar shown or thread not cut:\n%s", view)
	}
	chatModel = pressAndRun(t, chatModel, letter('G'))
	view = plainView(chatModel)
	assertContains(t, view, "reason 60")
	if strings.Contains(view, "why?") {
		t.Errorf("thread not scrolled:\n%s", view)
	}
	if row, _ := chatModel.reviewPage.shownRows(); row[chatModel.reviewPage.cursor].Plain != "+new" {
		t.Errorf("diff cursor moved to %q", row[chatModel.reviewPage.cursor].Plain)
	}

	chatModel = pressAndRun(t, chatModel, letter('R'))
	assertInOrder(t, plainView(chatModel), "Threads", "reason 60", "reply to c1")
	chatModel = typeText(t, chatModel, "ok")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if len(chat.threadReplies) != 1 || chat.threadReplies[0] != "c1: ok" {
		t.Fatalf("replies %q", chat.threadReplies)
	}
	assertInOrder(t, plainView(chatModel), "reason 60", "you · queued", "ok")

	chatModel = pressAndRun(t, chatModel, escKey)
	view = plainView(chatModel)
	assertContains(t, view, "All changes")
	if strings.Contains(view, "Threads ·") {
		t.Errorf("pane still open:\n%s", view)
	}
}

func TestReviewThreadPaneTakesANarrowPage(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey, letter('j'), letter('c'))
	chatModel = typeText(t, chatModel, "why?")
	chatModel = pressAndRun(t, chatModel, enterKey)
	comment := chat.reviews[0][0]
	comment.ID = "c1"
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}})
	chatModel = resized(chatModel, 80, 40)
	chatModel = pressAndRun(t, chatModel, enterKey)
	view := plainView(chatModel)
	assertInOrder(t, view, "Threads · x.go:2", "you · c1", "why?")
	if strings.Contains(view, "+more") || strings.Contains(view, "All changes") {
		t.Errorf("diff or sidebar next to a narrow pane:\n%s", view)
	}
}

func TestCursorHighlightCoversTheDiffsBackgrounds(t *testing.T) {
	diffLine := "\x1b[32;48;2;0;60;0m+new\x1b[48;5;22mword\x1b[42m!\x1b[38;2;0;48;0mfg\x1b[0m"
	highlighted := highlightCursor(diffLine, 20)
	parts := strings.Split(highlighted, cursorBackground)
	if len(parts) != 6 {
		t.Fatalf("cursor background put after %d sequences, want 5 and at the start: %q", len(parts)-1, highlighted)
	}
	if strings.Contains(highlighted, "0;48;0m"+cursorBackground) {
		t.Errorf("a foreground colour of 48 read as a background: %q", highlighted)
	}
}
