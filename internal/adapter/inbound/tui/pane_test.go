package tui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var (
	tabKey      = tea.KeyPressMsg{Code: tea.KeyTab}
	shiftTabKey = tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	pgDownKey   = tea.KeyPressMsg{Code: tea.KeyPgDown}
)

func letter(character rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: character, Text: string(character)}
}

func resized(chatModel model, width, height int) model {
	updated, _ := chatModel.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return updated.(model)
}

var callStart = time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)

func finishedAfter(id string, duration time.Duration, entry domain.ToolFinished) domain.ChatUpdate {
	entry.ToolUseID, entry.Started, entry.Finished = id, callStart, callStart.Add(duration)
	return domain.EntryAdded{Entry: entry}
}

// sessionModel has two turns: the second with an edit, a command, a
// subagent and a denied write, and some text between the first calls and
// the rest.
func sessionModel(chat *fakeChat, width int) model {
	edit := &domain.FileEdit{Path: "/work/api/x.go", Hunks: []domain.Hunk{{
		OldStart: 3, OldLines: 1, NewStart: 3, NewLines: 1,
		Lines: []domain.DiffLine{{Kind: domain.LineRemoved, OldNo: 3, Text: "old"}, {Kind: domain.LineAdded, NewNo: 3, Text: "new"}},
	}}}
	chatModel := apply(resized(newTestModel(chat), width, 40),
		domain.TurnStarted{Index: 1},
		called("r1", "Read", map[string]any{"file_path": "/work/api/x.go", "offset": 10.0, "limit": 50.0}),
		finishedAfter("r1", 100*time.Millisecond, domain.ToolFinished{Output: "a\nb\nc"}),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "first answer"}},
		domain.EntryAdded{Entry: domain.TurnRecorded{Turn: domain.Turn{Index: 1}}},
		domain.TurnStarted{Index: 2},
		called("e1", "Edit", map[string]any{"file_path": "/work/api/x.go", "old_string": "old", "new_string": "new"}),
		finishedAfter("e1", 0, domain.ToolFinished{Edit: edit}),
		called("b1", "Bash", map[string]any{"command": "go test ./...\ngo vet ./...", "description": "Run the tests"}),
		finishedAfter("b1", 1200*time.Millisecond, domain.ToolFinished{Command: &domain.CommandOutput{Stdout: "ok  pkg", Stderr: "warning: x"}}),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "second answer"}},
		called("a1", "Agent", map[string]any{"subagent_type": "Explore", "description": "find callers", "prompt": "Find every caller."}),
		calledBy("a1", "s1", "Grep"), calledBy("a1", "s2", "Read"),
		finished("s1"), finished("s2"),
		finishedAfter("a1", 0, domain.ToolFinished{Output: "see report", Subagent: &domain.SubagentRun{
			AgentType: "Explore", Status: "completed", Report: "# Callers\n\n- `a.go`", ToolUseCount: 3, Duration: 6600 * time.Millisecond,
		}}),
		called("w1", "Write", map[string]any{"file_path": "/work/new.txt", "content": "hi\n"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "w1", IsError: true, NotRun: domain.NotRunDenied, Output: "The user doesn't want to proceed with this tool use."}},
	)
	return chatModel
}

func TestPaneIsHiddenUntilCtrlO(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 160)
	if view := plainView(chatModel); strings.Contains(view, "[Tools]") || !strings.Contains(view, ": command") {
		t.Fatalf("pane shown or not offered:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, command("tooluse"))
	view := plainView(chatModel)
	if !chatModel.pane.open || !chatModel.pane.focused || chatModel.chatWidth() != 80 {
		t.Fatalf("pane %+v, chat width %d", chatModel.pane, chatModel.chatWidth())
	}
	split := lineWith(t, view, "[Tools]")
	if !strings.Contains(split, "│[Tools]") {
		t.Errorf("not split: %q", split)
	}
	lineWith(t, view, "second answer")
	for _, line := range strings.Split(chatModel.View().Content, "\n") {
		if width := lipgloss.Width(line); width > 160 {
			t.Errorf("line %d wide: %q", width, stripANSI(line))
		}
	}
	if status := lineWith(t, view, "j/k select"); !strings.Contains(status, "esc close") || strings.Contains(status, "enter send") {
		t.Errorf("status %q", status)
	}
}

func TestNarrowPaneCoversTheChatWhileFocused(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 110), command("tooluse"))
	view := plainView(chatModel)
	if !strings.HasPrefix(lineWith(t, view, "[Tools]"), "[Tools]") || strings.Contains(view, "second answer") {
		t.Fatalf("no overlay:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, shiftTabKey)
	view = plainView(chatModel)
	if strings.Contains(view, "[Tools]") || !strings.Contains(view, "second answer") || !strings.Contains(view, "tab pane") {
		t.Fatalf("chat not back:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, tabKey)
	if !strings.Contains(plainView(chatModel), "[Tools]") {
		t.Error("tab does not show the pane again")
	}
	chatModel, _ = press(t, chatModel, escKey)
	if chatModel.pane.open || strings.Contains(plainView(chatModel), "[Tools]") {
		t.Error("esc does not close the pane")
	}
}

func TestFocusKeys(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := press(t, sessionModel(chat, 160), command("tooluse"))

	chatModel, _ = press(t, chatModel, tabKey)
	if chatModel.pane.tab != changesTab || !strings.Contains(plainView(chatModel), "[Changes]") {
		t.Errorf("tab does not switch tabs: %+v", chatModel.pane)
	}
	for range len(chatModel.visibleTabs()) - 1 {
		chatModel, _ = press(t, chatModel, tabKey)
	}
	if chatModel.pane.tab != toolsTab {
		t.Error("tab does not switch back")
	}

	chatModel, _ = press(t, chatModel, letter('i'), letter('j'), letter('k'))
	if chatModel.input.Value() != "" || chatModel.inserting {
		t.Error("keys for the pane reached the input")
	}
	chatModel, _ = press(t, chatModel, shiftTabKey)
	chatModel = typeText(t, chatModel, "jk")
	if chatModel.pane.focused || chatModel.input.Value() != "jk" || !chatModel.pane.open {
		t.Errorf("shift+tab: pane %+v, input %q", chatModel.pane, chatModel.input.Value())
	}
	if status := lineWith(t, plainView(chatModel), "enter send"); !strings.Contains(status, "ctrl+c interrupt") || !strings.Contains(status, "tab pane") {
		t.Errorf("status %q", status)
	}

	chatModel, _ = press(t, chatModel, escKey)
	if chat.interrupts != 0 || !chatModel.pane.open {
		t.Errorf("esc with input focus: %d interrupts, pane %+v", chat.interrupts, chatModel.pane)
	}
	chatModel, _ = press(t, chatModel, ctrlC)
	if chat.interrupts != 1 || !chatModel.pane.open {
		t.Errorf("ctrl+c with input focus: %d interrupts, pane %+v", chat.interrupts, chatModel.pane)
	}
	chatModel, _ = press(t, chatModel, tabKey, escKey)
	if chat.interrupts != 1 || chatModel.pane.open || chatModel.pane.focused {
		t.Errorf("esc with pane focus: %d interrupts, pane %+v", chat.interrupts, chatModel.pane)
	}
	chatModel, _ = press(t, chatModel, tabKey)
	if chatModel.pane.focused {
		t.Error("tab focused a closed pane")
	}
}

func TestToolListGroupsCallsUnderTurns(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"))
	rows, _ := chatModel.selection()
	var listed []string
	for _, row := range rows {
		listed = append(listed, strings.Join(strings.Fields(stripANSI(renderToolRow(row, "/work", 70, false, false))), " "))
	}
	want := []string{
		"turn 1",
		"✓ Read api/x.go 0.1s",
		"turn 2",
		"✓ Edit api/x.go +1 −1",
		"✓ Bash Run the tests 1.2s",
		"▸ ✓ Agent Explore · find callers 2 calls · 6.6s",
		"⊘ Write new.txt",
	}
	if !reflect.DeepEqual(listed, want) {
		t.Errorf("rows\n%s\nwant\n%s", strings.Join(listed, "\n"), strings.Join(want, "\n"))
	}
}

func TestToolListFollowsTheNewestCallUntilSelected(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"))
	if call := chatModel.selectedCall(); call.called.ID != "w1" {
		t.Fatalf("selected %s", call.called.ID)
	}
	chatModel = apply(chatModel, called("b2", "Bash", map[string]any{"command": "make"}))
	if call := chatModel.selectedCall(); call.called.ID != "b2" {
		t.Fatalf("does not follow: %s", call.called.ID)
	}
	if !strings.Contains(lineWith(t, plainView(chatModel), "make"), "◌") {
		t.Error("running call without ◌")
	}
	chatModel, _ = press(t, chatModel, letter('k'), letter('k'))
	chatModel = apply(chatModel, called("b3", "Bash", map[string]any{"command": "make install"}))
	if call := chatModel.selectedCall(); call.called.ID != "a1" {
		t.Errorf("selection moved: %s", call.called.ID)
	}
	chatModel, _ = press(t, chatModel, letter('k'), letter('k'), letter('k'), letter('k'))
	if call := chatModel.selectedCall(); call.called.ID != "r1" {
		t.Errorf("k skips headers to the first call: %s", call.called.ID)
	}
	chatModel, _ = press(t, chatModel, shiftTabKey, command("tooluse"))
	if call := chatModel.selectedCall(); call.called.ID != "b3" {
		t.Errorf("ctrl+o does not follow again: %s", call.called.ID)
	}
}

func TestChatMarksTheGroupOfTheSelectedCall(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 160)
	view := plainView(chatModel)
	if strings.Contains(view, "◂") || strings.Count(view, "▸") != 3 {
		t.Fatalf("marks before opening:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, command("tooluse"))
	if line := lineWith(t, plainView(chatModel), "Ran 1 subagent"); !strings.Contains(line, "◂") {
		t.Errorf("newest group not marked: %q", line)
	}
	chatModel, _ = press(t, chatModel, letter('k'), letter('k'))
	view = plainView(chatModel)
	if line := lineWith(t, view, "Edited 1 file"); !strings.Contains(line, "◂") {
		t.Errorf("selected group not marked: %q", line)
	}
	if strings.Count(view, "◂") != 1 {
		t.Errorf("more than one mark:\n%s", view)
	}
}

func TestSubagentRowsExpandAndCollapse(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"), letter('k'))
	if strings.Contains(plainView(chatModel), "    ✓ Grep") {
		t.Fatal("subagent expanded by default")
	}
	chatModel, _ = press(t, chatModel, letter('l'))
	view := plainView(chatModel)
	if chatModel.pane.fullscreen || !strings.Contains(view, "    ✓ Grep") || !strings.Contains(view, "▾ ✓ Agent") {
		t.Fatalf("l does not expand:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, letter('j'), letter('j'))
	if call := chatModel.selectedCall(); call.called.ID != "s2" {
		t.Fatalf("selected %s", call.called.ID)
	}
	chatModel, _ = press(t, chatModel, letter('h'))
	if call := chatModel.selectedCall(); call.called.ID != "a1" || strings.Contains(plainView(chatModel), "    ✓ Grep") {
		t.Errorf("h does not collapse to the subagent: %s", call.called.ID)
	}
	chatModel, _ = press(t, chatModel, letter('l'))
	if !chatModel.pane.expanded["a1"] {
		t.Error("l expands no more")
	}
}

func TestEnterOnAnAgentRowOpensItsTab(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"), letter('k'), enterKey)
	if chatModel.agent != "a1" || chatModel.pane.fullscreen {
		t.Fatalf("agent %q, fullscreen %v", chatModel.agent, chatModel.pane.fullscreen)
	}
	if call := chatModel.selectedCall(); call == nil || call.called.ID != "s2" {
		t.Errorf("tools of the agent: %+v", call)
	}
}

func detailOf(t *testing.T, chatModel model, id string) string {
	t.Helper()
	call := chatModel.transcript.calls[id]
	if call == nil {
		t.Fatalf("no call %s", id)
	}
	return stripANSI(strings.Join(chatModel.detailLines(call, 70), "\n"))
}

func assertContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
}

func TestBashDetail(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 160)
	assertContains(t, detailOf(t, chatModel, "b1"),
		"✓ Bash · done · 1.2s", "$ go test ./...\n  go vet ./...", "Run the tests",
		"── stdout ──", "ok  pkg", "── stderr ──", "warning: x", "── exit 0 · 1.2s ──")

	chatModel = apply(chatModel,
		called("b2", "Bash", map[string]any{"command": "false"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b2", IsError: true, Output: "out\nerr", Command: &domain.CommandOutput{ExitCode: 2}, Truncated: true}},
	)
	failed := detailOf(t, chatModel, "b2")
	assertContains(t, failed, "✗ Bash · failed", "── output ──", "─\nout\nerr\n──", "── exit 2 ──", "… cut at 64 KB")
	if strings.Contains(failed, "Exit code 2") || strings.Contains(failed, "stdout") {
		t.Errorf("failed command:\n%s", failed)
	}
}

func TestCopyBashCommand(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"), letter('k'), letter('k'))
	chatModel, cmd := press(t, chatModel, letter('y'))
	if cmd == nil || !reflect.DeepEqual(cmd(), tea.SetClipboard("go test ./...\ngo vet ./...")()) {
		t.Fatal("y does not copy the command")
	}
	if !strings.Contains(plainView(chatModel), "command copied") {
		t.Error("no notice")
	}
	chatModel, _ = press(t, chatModel, letter('k'))
	if _, cmd = press(t, chatModel, letter('y')); cmd != nil {
		t.Error("y copies a non-Bash call")
	}
}

func TestEditDetailGoesThroughTheDiffFilter(t *testing.T) {
	link := "\x1b]8;;file:///work/api/x.go\x1b\\x.go\x1b]8;;\x1b\\"
	chat := &fakeChat{rendered: domain.RenderedDiff{Rows: []domain.DiffRow{
		{Kind: domain.RowFileHeader, Plain: "diff --git a/api/x.go b/api/x.go", Colored: link},
		{Kind: domain.RowHunkHeader, Plain: "@@ -3 +3 @@", Colored: "\x1b[34m@@ -3 +3 @@\x1b[0m"},
		{Kind: domain.RowLine, Plain: "-old", Colored: "\x1b[31m-old" + strings.Repeat("x", 200) + "\x1b[0K\x1b[0m"},
		{Kind: domain.RowLine, Plain: "+new", Colored: "\x1b[32m+new\x1b[0m"},
	}}}
	chatModel, cmd := press(t, sessionModel(chat, 160), command("tooluse"), letter('k'), letter('k'), letter('k'))
	if call := chatModel.selectedCall(); call.called.ID != "e1" || cmd == nil {
		t.Fatalf("selected %s, cmd %v", call.called.ID, cmd)
	}
	assertContains(t, detailOf(t, chatModel, "e1"), "api/x.go  +1 −1", "@@ -3,1 +3,1 @@", "-   3 old", "+   3 new")

	msg := cmd()
	wantChange := domain.FileChange{Path: "api/x.go", Before: "\n\nold\n", After: "\n\nnew\n"}
	if len(chat.changes) != 1 || chat.changes[0] != wantChange {
		t.Fatalf("changes %+v", chat.changes)
	}
	updated, cmd := chatModel.Update(msg)
	chatModel = updated.(model)
	if cmd != nil {
		t.Error("rendered twice")
	}
	detail := detailOf(t, chatModel, "e1")
	assertContains(t, detail, "@@ -3 +3 @@", "-oldxxx", "+new")
	if strings.Contains(detail, "diff --git") || strings.Contains(detail, "-   3 old") {
		t.Errorf("detail:\n%s", detail)
	}
	for _, line := range strings.Split(chatModel.View().Content, "\n") {
		if strings.Contains(line, "\x1b]8;") || strings.Contains(line, "\x1b[0K") {
			t.Errorf("escape left in %q", line)
		}
		if width := lipgloss.Width(line); width > 160 {
			t.Errorf("line %d wide", width)
		}
	}
}

func TestDeniedWriteShowsReasonAndChange(t *testing.T) {
	chat := &fakeChat{}
	chatModel, cmd := press(t, sessionModel(chat, 160), command("tooluse"))
	detail := detailOf(t, chatModel, "w1")
	assertContains(t, detail, "⊘ Write · denied", "new.txt", "⊘ denied\nThe user doesn't want to proceed", "+ hi")
	if strings.Contains(detail, "error") {
		t.Errorf("denial shown as an error:\n%s", detail)
	}
	if cmd == nil {
		t.Fatal("no diff requested")
	}
	cmd()
	if want := (domain.FileChange{Path: "new.txt", After: "hi\n", Created: true}); len(chat.changes) != 1 || chat.changes[0] != want {
		t.Errorf("changes %+v", chat.changes)
	}
}

func TestInterruptedAndOpenCallDetails(t *testing.T) {
	chatModel := apply(sessionModel(&fakeChat{}, 160),
		called("b2", "Bash", map[string]any{"command": "sleep 100"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b2", IsError: true, NotRun: domain.NotRunInterrupted, Output: "[Request interrupted by user for tool use]"}},
		called("b3", "Bash", map[string]any{"command": "sleep 200"}),
	)
	assertContains(t, detailOf(t, chatModel, "b2"), "■ Bash · interrupted", "■ interrupted\n[Request interrupted by user")
	assertContains(t, detailOf(t, chatModel, "b3"), "Bash · running", "running…")
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.TurnRecorded{Turn: domain.Turn{Index: 2, Status: domain.TurnFailed}}})
	assertContains(t, detailOf(t, chatModel, "b3"), "■ Bash · interrupted", "no result")
}

func TestReadSearchAndMCPDetails(t *testing.T) {
	chatModel := apply(sessionModel(&fakeChat{}, 160),
		called("g1", "Grep", map[string]any{"pattern": "TODO", "path": "/work/api", "output_mode": "files_with_matches"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "g1", Output: "Found 2 files\napi/a.go\napi/b.go"}},
		called("m1", "mcp__atlassian__getJiraIssue", map[string]any{"issueKey": "AB-1", "fields": []any{"summary"}, "options": map[string]any{"expand": "names"}}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "m1", Output: `{"key":"AB-1"}`}},
	)
	assertContains(t, detailOf(t, chatModel, "r1"), "api/x.go", "lines 10–59", "3 lines read · content collapsed")
	assertContains(t, detailOf(t, chatModel, "g1"), "pattern: TODO", "path: api", "output_mode: files_with_matches", "Found 2 files · matches collapsed")
	assertContains(t, detailOf(t, chatModel, "m1"), "atlassian · getJiraIssue · done",
		"{\n  \"fields\": [\n    \"summary\"\n  ],\n  \"issueKey\": \"AB-1\",\n  \"options\": {\n    \"expand\": \"names\"\n  }\n}",
		"── result ──", "{\n  \"key\": \"AB-1\"\n}")
}

func TestSubagentDetail(t *testing.T) {
	detail := detailOf(t, sessionModel(&fakeChat{}, 160), "a1")
	assertContains(t, detail, "✓ Agent · done · 6.6s", "Explore · 2 calls", "find callers", "── prompt ──", "─\nFind every caller.",
		"── calls ──", "✓ Grep", "✓ Read", "── report ──", "Callers", "a.go")
	if strings.Contains(detail, "see report") || strings.Contains(detail, "# Callers") {
		t.Errorf("report not rendered:\n%s", detail)
	}
}

func TestFullScreenDetailAndScrolling(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 160, 20),
		called("b1", "Bash", map[string]any{"command": "seq 100"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b1", Command: &domain.CommandOutput{Stdout: strings.Repeat("line\n", 99) + "last"}}},
	)
	chatModel, _ = press(t, chatModel, command("tooluse"), enterKey)
	view := plainView(chatModel)
	if !chatModel.pane.fullscreen || strings.Contains(view, "[Tools]") || !strings.HasPrefix(lineWith(t, view, "$ seq 100"), "$ seq 100") {
		t.Fatalf("not full screen:\n%s", view)
	}
	lineWith(t, view, "esc back")
	for range 10 {
		chatModel, _ = press(t, chatModel, pgDownKey)
	}
	view = plainView(chatModel)
	if !strings.Contains(view, "last") || strings.Contains(view, "$ seq 100") {
		t.Errorf("pgdown does not scroll to the end:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, escKey)
	if chatModel.pane.fullscreen || !chatModel.pane.open || !strings.Contains(plainView(chatModel), "[Tools]") {
		t.Error("esc does not leave full screen for the pane")
	}
}

func TestFitLine(t *testing.T) {
	row := "\x1b]8;;file:///a\x1b\\\x1b[31mabcdef\x1b[0K\x1b]8;;\x07\tz"
	fitted := fitLine(row, 6)
	if strings.Contains(fitted, "\x1b]8") || strings.Contains(fitted, "[0K") || stripANSI(fitted) != "abcde…" || lipgloss.Width(fitted) != 6 {
		t.Errorf("fitted %q", fitted)
	}
	if padded := fitLine("ab", 4); padded != "ab  " {
		t.Errorf("padded %q", padded)
	}
}

func TestSidesOfKeepsLineNumbers(t *testing.T) {
	before, after := sidesOf([]domain.Hunk{
		{OldStart: 2, NewStart: 2, Lines: []domain.DiffLine{{Kind: domain.LineContext, Text: "a"}, {Kind: domain.LineAdded, Text: "b"}}},
		{OldStart: 5, NewStart: 6, Lines: []domain.DiffLine{{Kind: domain.LineRemoved, Text: "c", NoNewlineAtEnd: true}, {Kind: domain.LineAdded, Text: "d"}}},
	})
	if before != "\na\n\n\nc" || after != "\na\nb\n\n\nd\n" {
		t.Errorf("before %q, after %q", before, after)
	}
}

func TestToolListShowsTheCallsDescription(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		called("b1", "Bash", map[string]any{"command": "cd /work && nix develop -c go test ./...", "description": "Run the tests"}),
		called("b2", "Bash", map[string]any{"command": "make\nmake install"}),
		called("m1", "mcp__docs__lookup", map[string]any{"query": "ports", "description": "Find the port docs"}),
		called("m2", "mcp__docs__lookup", map[string]any{"query": "adapters"}),
		called("x1", "Custom", map[string]any{"description": "Do the custom thing", "argument": "a"}),
	)
	want := map[string]string{
		"b1": "Run the tests",
		"b2": "make …",
		"m1": "docs · Find the port docs",
		"m2": "docs · adapters",
		"x1": "Do the custom thing",
	}
	for id, argument := range want {
		if got := callArgument(chatModel.transcript.calls[id], "/work"); got != argument {
			t.Errorf("%s: %q, want %q", id, got, argument)
		}
	}
}
