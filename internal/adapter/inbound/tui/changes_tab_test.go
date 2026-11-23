package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func (chat *fakeChat) RenderDiff(_ context.Context, scope port.DiffScope, target port.DiffTarget) ([]domain.RenderedDiff, error) {
	if scope.Kind == port.ScopeToolCall || scope.Kind == port.ScopeAgent || scope.Kind == port.ScopeWorktree {
		chat.callRequests = append(chat.callRequests, scope)
		return chat.callDiffs[scope], chat.callErrors[scope]
	}
	chat.diffRequests = append(chat.diffRequests, scope.Turn)
	if err := chat.diffErrors[scope.Turn]; err != nil {
		return nil, err
	}
	return chat.diffs[scope.Turn], nil
}

func (chat *fakeChat) HostDiffView(_ context.Context, scope port.DiffScope, target port.DiffTarget, sideBySide bool) (domain.HostCommand, error) {
	chat.hostViews = append(chat.hostViews, fmt.Sprintf("%d %s/%s %v", scope.Turn, target.Repo, target.Path, sideBySide))
	if sideBySide {
		return domain.HostCommand{}, fmt.Errorf("pager less: %w", domain.ErrNoSideBySide)
	}
	return domain.HostCommand{Argv: []string{"git", "diff"}, Dir: "/snapshots/api.git"}, nil
}

func (chat *fakeChat) FilePath(_ port.DiffScope, target port.DiffTarget) (string, error) {
	if chat.workspaceRoot == "" {
		return "", errors.New("no workspace")
	}
	return filepath.Join(chat.workspaceRoot, target.Repo, target.Path), nil
}

func (chat *fakeChat) SendReview(_ context.Context, comments []domain.ReviewComment, text string) error {
	chat.reviews = append(chat.reviews, comments)
	return nil
}

// renderedOf lays files out like the diff renderer, with coloured rows.
func renderedOf(snapshot string, files ...domain.FileDiff) domain.RenderedDiff {
	rendered := domain.RenderedDiff{Files: files, Coloring: domain.DiffColoredByFilter, Snapshot: snapshot}
	add := func(kind domain.DiffRowKind, file, hunk, line int, plain, color string) {
		rendered.Rows = append(rendered.Rows, domain.DiffRow{Kind: kind, File: file, Hunk: hunk, Line: line, Plain: plain, Colored: "\x1b[" + color + "m" + plain + "\x1b[0m"})
	}
	for fileIndex, file := range files {
		add(domain.RowFileHeader, fileIndex, -1, -1, "diff --git a/"+file.Path()+" b/"+file.Path(), "1")
		if file.Binary {
			add(domain.RowFileHeader, fileIndex, -1, -1, "Binary files differ", "1")
		}
		for hunkIndex, hunk := range file.Hunks {
			add(domain.RowHunkHeader, fileIndex, hunkIndex, -1, fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines), "36")
			for lineIndex, line := range hunk.Lines {
				marker, color := " ", "0"
				switch line.Kind {
				case domain.LineAdded:
					marker, color = "+", "32"
				case domain.LineRemoved:
					marker, color = "-", "31"
				}
				add(domain.RowLine, fileIndex, hunkIndex, lineIndex, marker+line.Text, color)
			}
		}
	}
	return rendered
}

func contextLine(oldNo, newNo int, text string) domain.DiffLine {
	return domain.DiffLine{Kind: domain.LineContext, OldNo: oldNo, NewNo: newNo, Text: text}
}

func addedLine(newNo int, text string) domain.DiffLine {
	return domain.DiffLine{Kind: domain.LineAdded, NewNo: newNo, Text: text}
}

func removedLine(oldNo int, text string) domain.DiffLine {
	return domain.DiffLine{Kind: domain.LineRemoved, OldNo: oldNo, Text: text}
}

var (
	xGo = domain.FileDiff{Repo: "api", OldPath: "x.go", NewPath: "x.go", Hunks: []domain.Hunk{
		{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 4, Lines: []domain.DiffLine{
			contextLine(1, 1, "package x"), removedLine(2, "old"), addedLine(2, "new"), addedLine(3, "more"), contextLine(3, 4, "end"),
		}},
		{OldStart: 10, OldLines: 1, NewStart: 11, NewLines: 2, Lines: []domain.DiffLine{contextLine(10, 11, "a"), addedLine(12, "b")}},
	}}
	yGo   = domain.FileDiff{Repo: "api", NewPath: "y.go", Status: domain.FileAdded, Hunks: []domain.Hunk{{NewStart: 1, NewLines: 1, Lines: []domain.DiffLine{addedLine(1, "hello")}}}}
	logo  = domain.FileDiff{Repo: "api", OldPath: "logo.png", NewPath: "logo.png", Binary: true}
	zTs   = domain.FileDiff{Repo: "web", OldPath: "z.ts", NewPath: "z.ts", Hunks: []domain.Hunk{{OldStart: 5, OldLines: 1, NewStart: 5, Lines: []domain.DiffLine{removedLine(5, "gone")}}}}
	turn1 = domain.Turn{Index: 1, Before: domain.SnapshotSet{"api": "b1"}}
	turn2 = domain.Turn{Index: 2, Before: domain.SnapshotSet{"api": "a1", "web": "w1"}}
)

func changesChat() *fakeChat {
	return &fakeChat{
		turns: []domain.Turn{turn1, turn2},
		diffs: map[int][]domain.RenderedDiff{
			0: {renderedOf("now", xGo, yGo), renderedOf("nowweb", zTs)},
			1: {renderedOf("a1", yGo)},
			2: {renderedOf("a2", xGo, yGo, logo), renderedOf("w2", zTs)},
		},
	}
}

// runCmd runs cmd and feeds every message it yields back into the model.
func runCmd(t *testing.T, chatModel model, cmd tea.Cmd) model {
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
		case diffLoadedMsg, hostViewMsg, modelsLoadedMsg, modelSetMsg, sessionsLoadedMsg, mcpServersLoadedMsg, mcpReconnectedMsg, mcpSignInStartedMsg, mcpSignInFinishedMsg:
			updated, followUp := chatModel.Update(msg)
			chatModel = updated.(model)
			if _, isHostView := msg.(hostViewMsg); !isHostView {
				pending = append(pending, followUp)
			} else if followUp != nil {
				chatModel.notice += " [exec]"
			}
		}
	}
	return chatModel
}

func pressAndRun(t *testing.T, chatModel model, keys ...tea.KeyPressMsg) model {
	t.Helper()
	for _, key := range keys {
		var cmd tea.Cmd
		chatModel, cmd = press(t, chatModel, key)
		chatModel = runCmd(t, chatModel, cmd)
	}
	return chatModel
}

func assertFits(t *testing.T, chatModel model, width int) {
	t.Helper()
	for _, line := range strings.Split(chatModel.View().Content, "\n") {
		if lineWidth := lipgloss.Width(line); lineWidth > width {
			t.Errorf("line %d wide: %q", lineWidth, stripANSI(line))
		}
	}
}

func TestChangesTabListsFilesAndDiff(t *testing.T) {
	chat := changesChat()
	chat.diffs[2][0].Fallback = "diff filter \"delta\" turned 9 lines into 8"
	chatModel := resized(newTestModel(chat), 160, 40)
	chatModel, _ = press(t, chatModel, command("changes"))
	chatModel, cmd := press(t, chatModel, letter('t'))
	if !strings.Contains(plainView(chatModel), "loading…") {
		t.Errorf("no loading state:\n%s", plainView(chatModel))
	}
	chatModel = runCmd(t, chatModel, cmd)
	if len(chat.diffRequests) != 1 || chat.diffRequests[0] != 2 {
		t.Fatalf("requests %v", chat.diffRequests)
	}
	view := plainView(chatModel)
	if bar := lineWith(t, view, "[Changes]"); !strings.Contains(bar, "turn 2 of 2 (live)") {
		t.Errorf("tab bar %q", bar)
	}
	assertContains(t, view, "api", "3 files +4 −1", "  M x.go", "+3 −1", "  A y.go", "logo.png", "binary", "web", "1 file +0 −1", "  M z.ts")
	assertContains(t, view, "@@ -1,3 +1,4 @@", "-old", "+new", "@@ -10,1 +11,2 @@", "+b")
	if strings.Count(view, "turned 9 lines into 8") != 1 {
		t.Errorf("fallback not shown once:\n%s", view)
	}
	if strings.Contains(view, "diff --git") {
		t.Error("file header shown for a file with hunks")
	}
	if !strings.Contains(chatModel.View().Content, "\x1b[32m+new") {
		t.Error("diff rows are not the coloured ones")
	}
	assertFits(t, chatModel, 160)
	if status := lineWith(t, view, "j/k file"); !strings.Contains(status, "t scope · [/] turn") {
		t.Errorf("status %q", status)
	}

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'))
	view = plainView(chatModel)
	assertContains(t, view, "diff --git a/logo.png", "Binary files differ")
	chatModel = pressAndRun(t, chatModel, letter('j'))
	assertContains(t, plainView(chatModel), "-gone")
	if strings.Contains(plainView(chatModel), "turned 9 lines") {
		t.Error("the other repo's fallback shown")
	}

	narrow := resized(chatModel, 110, 30)
	assertFits(t, narrow, 110)
	assertContains(t, plainView(narrow), "[Changes]", "-gone")
}

func TestChangesScopeKeys(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "branch") {
		t.Errorf("tab bar %q", bar)
	}
	assertContains(t, plainView(chatModel), "  M x.go", "  M z.ts", "2 files +4 −1")
	chatModel = pressAndRun(t, chatModel, letter('['))
	if chatModel.diffPane.scope.kind != port.ScopeBranch || !strings.Contains(chatModel.notice, "t picks") {
		t.Errorf("[ on the branch: scope %+v, notice %q", chatModel.diffPane.scope, chatModel.notice)
	}
	chatModel = pressAndRun(t, chatModel, letter('t'))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 2 of 2 (live)") {
		t.Errorf("tab bar %q", bar)
	}
	chatModel = pressAndRun(t, chatModel, letter('['))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 1 of 2") || strings.Contains(bar, "live") {
		t.Errorf("tab bar %q", bar)
	}
	if view := plainView(chatModel); !strings.Contains(view, "  A y.go") || strings.Contains(view, "x.go") {
		t.Errorf("turn 1:\n%s", view)
	}
	chatModel = pressAndRun(t, chatModel, letter('['), letter(']'), letter(']'))
	if !chatModel.diffPane.scope.latest || chatModel.shownTurn() != 2 {
		t.Errorf("scope %+v", chatModel.diffPane.scope)
	}
	if want := []int{0, 2, 1}; fmt.Sprint(chat.diffRequests) != fmt.Sprint(want) {
		t.Errorf("requests %v, want %v: turn diffs are cached", chat.diffRequests, want)
	}
	chatModel = pressAndRun(t, chatModel, letter('r'))
	if last := chat.diffRequests[len(chat.diffRequests)-1]; len(chat.diffRequests) != 4 || last != 2 {
		t.Errorf("r did not reload: %v", chat.diffRequests)
	}
	chatModel = pressAndRun(t, chatModel, letter('t'))
	assertContains(t, plainView(chatModel), "No tool call changed files yet.", "no tool calls")
	chatModel = pressAndRun(t, chatModel, letter('t'))
	assertContains(t, plainView(chatModel), "No agent changed files yet.")
	chatModel = pressAndRun(t, chatModel, letter('t'))
	if chatModel.diffPane.scope.kind != port.ScopeBranch || len(chat.diffRequests) != 4 {
		t.Errorf("scope %+v, requests %v", chatModel.diffPane.scope, chat.diffRequests)
	}
}

func TestChangesStepThroughTheRunningTurn(t *testing.T) {
	chat := changesChat()
	chat.running = 3
	chat.diffs[3] = []domain.RenderedDiff{renderedOf("now", zTs)}
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 3 of 3 (live)") {
		t.Errorf("tab bar %q", bar)
	}
	assertContains(t, plainView(chatModel), "  M z.ts")
	chatModel = pressAndRun(t, chatModel, letter('['))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 2 of 3") || strings.Contains(bar, "live") {
		t.Errorf("tab bar %q", bar)
	}
	chatModel = pressAndRun(t, chatModel, letter(']'), letter(']'))
	if !chatModel.diffPane.scope.latest || chatModel.shownTurn() != 3 {
		t.Errorf("scope %+v", chatModel.diffPane.scope)
	}
}

func TestChangesEmptyStates(t *testing.T) {
	chat := &fakeChat{}
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"))
	assertContains(t, plainView(chatModel), "No changes on the branch.")
	chatModel = pressAndRun(t, chatModel, letter('t'))
	assertContains(t, plainView(chatModel), "No turns yet. t shows another scope.", "no turns")

	chat.turns = []domain.Turn{{Index: 1, Before: domain.SnapshotSet{"api": "b"}}, {Index: 2}}
	chatModel = pressAndRun(t, chatModel, letter('t'), letter('t'), letter('t'), letter('t'))
	assertContains(t, plainView(chatModel), "Turn 2 has no snapshots: its changes are unknown.")
	chatModel = pressAndRun(t, chatModel, letter('['))
	assertContains(t, plainView(chatModel), "Turn 1 changed no files.")
	if fmt.Sprint(chat.diffRequests) != "[0 1]" {
		t.Errorf("requests %v", chat.diffRequests)
	}

	chat.diffErrors = map[int]error{0: errors.New("snapshot of api: disk full")}
	chatModel = pressAndRun(t, chatModel, letter('t'), letter('t'), letter('t'), letter('r'))
	assertContains(t, plainView(chatModel), "diff: snapshot of api: disk full")
}

func TestTurnRecordedRefreshesTheTab(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'))
	turn3 := domain.Turn{Index: 3, Before: domain.SnapshotSet{"api": "a2"}}
	chat.turns = append(chat.turns, turn3)
	chat.diffs[3] = []domain.RenderedDiff{renderedOf("a3", zTs)}
	updated, cmd := chatModel.Update(updateMsg{update: domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn3}}})
	chatModel = runCmd(t, updated.(model), cmd)
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 3 of 3") {
		t.Errorf("tab bar %q", bar)
	}
	answer := domain.Turn{Index: 4, Before: domain.SnapshotSet{"api": "a3"}, Stats: &domain.TurnStats{}}
	chat.turns = append(chat.turns, answer)
	updated, cmd = chatModel.Update(updateMsg{update: domain.EntryAdded{Entry: domain.TurnRecorded{Turn: answer}}})
	chatModel = runCmd(t, updated.(model), cmd)
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 3 of 4") {
		t.Errorf("a turn without changes moved the tab: %q", bar)
	}
	chatModel = pressAndRun(t, chatModel, letter('t'), letter('t'), letter('t'))
	turn5 := domain.Turn{Index: 5, Before: domain.SnapshotSet{"api": "a3"}}
	chat.turns = append(chat.turns, turn5)
	updated, cmd = chatModel.Update(updateMsg{update: domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn5}}})
	runCmd(t, updated.(model), cmd)
	// Turn 3 loads again once turn 4 ends it: until then it ended now.
	if fmt.Sprint(chat.diffRequests) != "[0 2 3 3 0 0]" {
		t.Errorf("requests %v: the branch is not reloaded", chat.diffRequests)
	}
}

func TestCommentOnSelectedLines(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'), enterKey)
	if !chatModel.diffPane.linesFocused || chatModel.shownRows()[chatModel.diffPane.cursor].Plain != "-old" {
		t.Fatalf("cursor not on the first change: %+v", chatModel.diffPane)
	}
	chatModel = pressAndRun(t, chatModel, letter('v'), letter('j'), letter('j'))
	assertContains(t, lineWith(t, plainView(chatModel), "j/k extend"), "c comment")
	chatModel = pressAndRun(t, chatModel, letter('t'))
	if chatModel.diffPane.scope.kind != port.ScopeTurn || chatModel.notice == "" {
		t.Error("scope changed under a selection")
	}
	turn3 := domain.Turn{Index: 3, Before: domain.SnapshotSet{"api": "a2"}}
	chat.turns = append(chat.turns, turn3)
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn3}})
	if chatModel.shownTurn() != 2 || !chatModel.diffPane.review.selecting {
		t.Errorf("a recorded turn moved the selection's diff: turn %d", chatModel.shownTurn())
	}
	chatModel = pressAndRun(t, chatModel, letter('c'))
	view := plainView(chatModel)
	assertContains(t, view, "comment on api/x.go:2-3", "INSERT", "esc normal")
	chatModel = typeText(t, chatModel, "explain these lines")
	if chatModel.input.Value() != "" {
		t.Error("the comment went to the chat input")
	}
	chatModel = pressAndRun(t, chatModel, enterKey)
	if len(chat.reviews) != 1 || len(chat.reviews[0]) != 1 {
		t.Fatalf("reviews %+v", chat.reviews)
	}
	comment := chat.reviews[0][0]
	wantExcerpt := []domain.DiffLine{removedLine(2, "old"), addedLine(2, "new"), addedLine(3, "more")}
	if comment.Repo != "api" || comment.Path != "x.go" || comment.Turn != 2 || comment.Snapshot != "a2" ||
		comment.Body != "explain these lines" || fmt.Sprint(comment.Excerpt) != fmt.Sprint(wantExcerpt) {
		t.Errorf("comment %+v", comment)
	}
	if chatModel.diffPane.review.active() || chatModel.notice != "comment sent" {
		t.Errorf("review %+v, notice %q", chatModel.diffPane.review, chatModel.notice)
	}
	if marked := lineWith(t, plainView(chatModel), "+more"); !strings.Contains(marked, "●+more") {
		t.Errorf("no marker: %q", marked)
	}
	if unmarked := lineWith(t, plainView(chatModel), " end"); strings.Contains(unmarked, "●") {
		t.Errorf("marker on an uncommented line: %q", unmarked)
	}

	comment.ID = "c3-1"
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}})
	assertContains(t, plainView(chatModel), "api/x.go:2-3 (turn 2)", "explain these lines")
}

func TestCommentEdgeCases(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'), enterKey)
	chatModel = pressAndRun(t, chatModel, letter('G'), letter('k'), letter('k'))
	if row := chatModel.shownRows()[chatModel.diffPane.cursor]; row.Kind != domain.RowHunkHeader {
		t.Fatalf("cursor on %+v", row)
	}
	chatModel = pressAndRun(t, chatModel, letter('c'))
	assertContains(t, plainView(chatModel), "comment on api/x.go:11-12")
	chatModel = pressAndRun(t, chatModel, escKey)
	if !chatModel.diffPane.review.composing || chatModel.inserting {
		t.Errorf("esc in insert mode leaves the editor: %+v", chatModel.diffPane.review)
	}
	assertContains(t, lineWith(t, plainView(chatModel), "NORMAL"), "i insert", "enter send", "esc cancel")
	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.diffPane.review.composing || !chatModel.diffPane.review.selecting {
		t.Errorf("esc in the editor: %+v", chatModel.diffPane.review)
	}
	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.diffPane.review.active() || !chatModel.diffPane.linesFocused {
		t.Errorf("esc on the selection: %+v", chatModel.diffPane)
	}
	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.diffPane.linesFocused || !chatModel.pane.open {
		t.Error("esc does not return to the file list")
	}

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'), enterKey, letter('c'))
	if chatModel.diffPane.review.composing || !strings.Contains(chatModel.notice, "nothing to comment on") {
		t.Errorf("binary file: review %+v, notice %q", chatModel.diffPane.review, chatModel.notice)
	}
	if len(chat.reviews) != 0 {
		t.Errorf("sent %+v", chat.reviews)
	}
}

func TestEnterInTheCommentsInsertModeIsANewline(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'), enterKey, letter('c'))
	assertContains(t, lineWith(t, plainView(chatModel), "INSERT"), "enter newline")
	chatModel, _ = press(t, chatModel, letter('a'), enterKey, letter('b'))
	if len(chat.reviews) != 0 || !chatModel.diffPane.review.composing {
		t.Fatalf("enter sent %+v", chat.reviews)
	}
	pressAndRun(t, chatModel, escKey, enterKey)
	if len(chat.reviews) != 1 || chat.reviews[0][0].Body != "a\nb" {
		t.Errorf("reviews %+v", chat.reviews)
	}
}

func TestCommentedLinesFromHistoryAreMarked(t *testing.T) {
	chat := changesChat()
	chat.history = []domain.ChatEntry{domain.UserComments{Comments: []domain.ReviewComment{{Repo: "api", Path: "y.go", Excerpt: []domain.DiffLine{addedLine(1, "hello")}}}}}
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'), letter('j'))
	assertContains(t, plainView(chatModel), "●+hello")
}

func TestHostView(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'), letter('D'))
	if fmt.Sprint(chat.hostViews) != "[2 api/x.go false]" || !strings.Contains(chatModel.notice, "[exec]") {
		t.Errorf("host views %v, notice %q", chat.hostViews, chatModel.notice)
	}
	chatModel = pressAndRun(t, chatModel, letter('S'))
	if chatModel.notice != "no side-by-side view: the diff pager is not delta" {
		t.Errorf("notice %q", chatModel.notice)
	}
	updated, _ := chatModel.Update(hostViewDoneMsg{err: errors.New("exit status 2")})
	if notice := updated.(model).notice; notice != "host view: exit status 2" {
		t.Errorf("notice %q", notice)
	}
}

func TestEditOpensTheSelectedFileInTheEditor(t *testing.T) {
	chat := changesChat()
	chat.workspaceRoot = t.TempDir()
	xPath := filepath.Join(chat.workspaceRoot, "api", "x.go")
	if err := os.MkdirAll(filepath.Dir(xPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xPath, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	editor := &fakeEditor{reply: "edited\n"}
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'))
	chatModel.editor = editor.edit
	chatModel, _ = press(t, chatModel, letter('e'))
	if editor.path != xPath || editor.line != 0 || editor.opened != "old\n" {
		t.Fatalf("editor opened %q at %d with %q", editor.path, editor.line, editor.opened)
	}
	loads := len(chat.diffRequests)
	updated, cmd := chatModel.Update(editor.done(nil))
	chatModel = runCmd(t, updated.(model), cmd)
	if len(chat.diffRequests) != loads+1 {
		t.Errorf("diff requests %v, want a reload after editing", chat.diffRequests)
	}

	chatModel = finishEditing(chatModel, editor, errors.New("exit status 1"))
	if chatModel.notice != "editor: exit status 1" {
		t.Errorf("notice %q", chatModel.notice)
	}

	editor.path = ""
	chatModel, _ = press(t, chatModel, letter('j'), letter('e'))
	if editor.path != "" || chatModel.notice != "y.go no longer exists" {
		t.Errorf("editor opened %q for a missing file, notice %q", editor.path, chatModel.notice)
	}
}

func TestEditWithTheLinesInFocusOpensTheCursorsLine(t *testing.T) {
	chat := changesChat()
	chat.workspaceRoot = t.TempDir()
	xPath := filepath.Join(chat.workspaceRoot, "api", "x.go")
	if err := os.MkdirAll(filepath.Dir(xPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	editor := &fakeEditor{}
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'), enterKey)
	chatModel.editor = editor.edit
	for _, test := range []struct {
		key  tea.KeyPressMsg
		want int
	}{
		{letter('g'), 1},
		{letter('j'), 1},
		{letter('j'), 2},
		{letter('j'), 2},
		{letter('j'), 3},
		{letter('G'), 12},
	} {
		chatModel, _ = press(t, chatModel, test.key, letter('e'))
		if editor.line != test.want {
			t.Errorf("cursor %d: line %d, want %d", chatModel.diffPane.cursor, editor.line, test.want)
		}
	}
}

func TestNewLineAt(t *testing.T) {
	for _, test := range []struct {
		name string
		file domain.FileDiff
		row  domain.DiffRow
		want int
	}{
		{"file header", xGo, domain.DiffRow{Kind: domain.RowFileHeader, Hunk: -1, Line: -1}, 0},
		{"hunk header", xGo, domain.DiffRow{Kind: domain.RowHunkHeader, Hunk: 1, Line: -1}, 11},
		{"added line", xGo, domain.DiffRow{Kind: domain.RowLine, Hunk: 0, Line: 3}, 3},
		{"removed line", xGo, domain.DiffRow{Kind: domain.RowLine, Hunk: 0, Line: 1}, 2},
		{"removed at the hunk's end", zTs, domain.DiffRow{Kind: domain.RowLine, Hunk: 0, Line: 0}, 5},
	} {
		if got := newLineAt(test.file, test.row); got != test.want {
			t.Errorf("%s: %d, want %d", test.name, got, test.want)
		}
	}
}

func TestLineSpan(t *testing.T) {
	rows := fileRows(renderedOf("s", xGo), 0)
	for _, test := range []struct {
		from, to        int
		wantFirst, want int
		found           bool
	}{
		{2, 2, 1, 1, true},
		{0, 0, 0, 4, true},
		{0, 2, 0, 1, true},
		{5, 7, 4, 5, true},
		{6, 6, 5, 6, true},
	} {
		first, last, found := lineSpan(rows, xGo, test.from, test.to)
		if first != test.wantFirst || last != test.want || found != test.found {
			t.Errorf("rows %d-%d: %d-%d %v, want %d-%d %v", test.from, test.to, first, last, found, test.wantFirst, test.want, test.found)
		}
	}
}

func TestCommentEditorOpensFramedBelowTheSelection(t *testing.T) {
	chatModel := pressAndRun(t, resized(newTestModel(changesChat()), 160, 40), command("changes"), letter('t'), enterKey, letter('v'), letter('j'), letter('c'))
	chatModel = typeText(t, chatModel, "why two lines?")
	lines := strings.Split(plainView(chatModel), "\n")
	selectionEnd := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "+new") })
	if selectionEnd < 0 {
		t.Fatalf("selection not on screen:\n%s", plainView(chatModel))
	}
	boxBottom := selectionEnd + commentEditorHeight
	wants := map[int]string{
		selectionEnd + 1: "comment on api/x.go:2",
		selectionEnd + 2: "╭",
		selectionEnd + 3: "│ why two lines?",
		boxBottom:        "╰",
		boxBottom + 1:    "+more",
	}
	for row, want := range wants {
		if row >= len(lines) || !strings.Contains(lines[row], want) {
			t.Errorf("row %d lacks %q:\n%s", row, want, strings.Join(lines, "\n"))
		}
	}
	assertFits(t, chatModel, 160)
}

func TestCommentEditorStaysInViewWhileScrolling(t *testing.T) {
	var addedLines []domain.DiffLine
	for number := 1; number <= 50; number++ {
		addedLines = append(addedLines, addedLine(number, fmt.Sprintf("line %d", number)))
	}
	long := domain.FileDiff{Repo: "api", NewPath: "long.go", Status: domain.FileAdded, Hunks: []domain.Hunk{{NewStart: 1, NewLines: 50, Lines: addedLines}}}
	chat := &fakeChat{turns: []domain.Turn{turn1}, diffs: map[int][]domain.RenderedDiff{1: {renderedOf("a1", long)}}}
	chatModel := resized(newTestModel(chat), 160, 30)
	chatModel = pressAndRun(t, chatModel, command("changes"), letter('t'), enterKey, letter('G'), letter('v'), letter('k'), letter('k'), letter('c'))
	cursor := chatModel.diffPane.cursor
	column, row := cellOf(t, chatModel, "+line 48", 0)
	for range 20 {
		chatModel = wheelAt(t, chatModel, column, row, tea.MouseWheelUp)
	}
	if chatModel.diffPane.cursor != cursor {
		t.Errorf("wheel moved the cursor under the editor: %d, was %d", chatModel.diffPane.cursor, cursor)
	}
	assertContains(t, plainView(chatModel), "+line 50", "comment on api/long.go:48-50", "╰")

	chatModel = pressAndRun(t, chatModel, escKey, escKey, escKey, letter('g'), letter('v'), letter('j'), letter('j'), letter('c'))
	for range 20 {
		chatModel = wheelAt(t, chatModel, column, row, tea.MouseWheelDown)
	}
	assertContains(t, plainView(chatModel), "@@ -0,0 +1,50 @@", "comment on api/long.go:1-2", "╰")
}

func TestFileStatusLettersAreColoured(t *testing.T) {
	for _, check := range []struct {
		status domain.FileStatus
		letter string
		colour string
	}{
		{domain.FileModified, "M", "\x1b[33m"},
		{domain.FileAdded, "A", "\x1b[32m"},
		{domain.FileDeleted, "D", "\x1b[31m"},
	} {
		diff := domain.RenderedDiff{Files: []domain.FileDiff{{Repo: "api", NewPath: "x.go", Status: check.status}}}
		for _, selected := range []bool{false, true} {
			row := renderChangeRow(diff, changeRow{repo: "api", fileIndex: 0}, 40, selected)
			want := check.colour + check.letter
			if selected {
				want = "\x1b[7;" + strings.TrimPrefix(check.colour, "\x1b[") + check.letter
			}
			if !strings.Contains(row, want) {
				t.Errorf("%s (selected %v) not coloured: %q", check.letter, selected, row)
			}
		}
	}
}

func TestStatLineCountsAreColoured(t *testing.T) {
	plain := styleStat("+3 −0 · 1.7s", dimStyle, false)
	for _, want := range []string{"\x1b[32m+3", "\x1b[31m−0", "\x1b[90m1.7s"} {
		if !strings.Contains(plain, want) {
			t.Errorf("stat %q lacks %q", plain, want)
		}
	}
	selected := styleStat("+3 −0", selectedStyle, true)
	for _, want := range []string{"\x1b[7;32m+3", "\x1b[7;31m−0"} {
		if !strings.Contains(selected, want) {
			t.Errorf("selected stat %q lacks %q", selected, want)
		}
	}
	if got := ansiStrip(styleStat("+3 −0 · 1.7s", dimStyle, false)); got != "+3 −0 · 1.7s" {
		t.Errorf("stat text %q", got)
	}
}
