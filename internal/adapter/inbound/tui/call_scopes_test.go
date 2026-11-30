package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func snapshotCall(parent, id, name string, input map[string]any, before string) domain.ChatUpdate {
	call := claudeCall(id, name, input)
	call.ParentToolUseID = parent
	call.Before = domain.SnapshotSet{"api": before}
	return domain.EntryAdded{Entry: call}
}

func snapshotFinished(id, after string) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: id, After: domain.SnapshotSet{"api": after}}}
}

func toolScope(toolUseID string) port.DiffScope {
	return port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: toolUseID}
}

func agentScope(agent string) port.DiffScope {
	return port.DiffScope{Kind: port.ScopeAgent, Agent: agent}
}

func editInput(path string) map[string]any {
	return map[string]any{"file_path": "/work/api/" + path, "old_string": "a", "new_string": "b"}
}

// snapshotsModel runs turn 1: the main agent edits x.go, reads, starts a
// subagent that edits y.go while the main agent edits w.go, and then the
// main agent's edit of v.go runs.
func snapshotsModel(t *testing.T, chat *fakeChat) model {
	t.Helper()
	chat.running = 1
	chat.callDiffs = map[port.DiffScope][]domain.RenderedDiff{
		toolScope("e1"):  {renderedOf("a1", xGo)},
		toolScope("a1"):  {renderedOf("a3", yGo)},
		toolScope("s1"):  {renderedOf("a2", yGo)},
		toolScope("e3"):  {renderedOf("a3", zTs)},
		toolScope("e2"):  {renderedOf("now", logo)},
		agentScope(""):   {renderedOf("a3", xGo)},
		agentScope("a1"): {renderedOf("a2", yGo)},
	}
	return apply(resized(newTestModel(chat), 160, 40),
		domain.TurnStarted{Index: 1},
		snapshotCall("", "e1", "Edit", editInput("x.go"), "a0"),
		snapshotFinished("e1", "a1"),
		called("r1", "Read", map[string]any{"file_path": "/work/api/readme.md"}),
		finished("r1"),
		snapshotCall("", "a1", "Agent", map[string]any{"subagent_type": "general-purpose", "description": "helper"}, "a1"),
		snapshotCall("a1", "s1", "Edit", editInput("y.go"), "a1"),
		snapshotCall("", "e3", "Edit", editInput("w.go"), "a1"),
		snapshotFinished("s1", "a2"),
		snapshotFinished("e3", "a3"),
		snapshotCall("a1", "s2", "Bash", map[string]any{"command": "go vet ./..."}, "a3"),
		snapshotFinished("s2", "a3"),
		snapshotFinished("a1", "a3"),
		snapshotCall("", "e2", "Edit", editInput("v.go"), "a3"),
	)
}

func applyAndRun(t *testing.T, chatModel model, updates ...domain.ChatUpdate) model {
	t.Helper()
	for _, update := range updates {
		updated, cmd := chatModel.Update(updateMsg{update: update})
		chatModel = runCmd(t, updated.(model), cmd)
	}
	return chatModel
}

func tabBar(t *testing.T, chatModel model) string {
	t.Helper()
	return lineWith(t, plainView(chatModel), "[Changes]")
}

func TestDOnAToolCallOpensItsChanges(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := press(t, snapshotsModel(t, chat), command("tooluse"))
	chatModel.pane.selectedID = "e1"
	chatModel.layout(false)
	assertContains(t, lineWith(t, plainView(chatModel), "j/k select"), "d changes")
	chatModel = pressAndRun(t, chatModel, letter('d'))
	if chatModel.pane.tab != changesTab || !slices.Contains(chat.callRequests, toolScope("e1")) {
		t.Fatalf("tab %v, requests %v", chatModel.pane.tab, chat.callRequests)
	}
	if bar := tabBar(t, chatModel); !strings.Contains(bar, "Edit api/x.go") || strings.Contains(bar, "live") {
		t.Errorf("tab bar %q", bar)
	}
	assertContains(t, plainView(chatModel), "  M x.go")

	chatModel = pressAndRun(t, chatModel, command("tooluse"))
	chatModel.pane.selectedID = "r1"
	chatModel = pressAndRun(t, chatModel, letter('d'))
	if chatModel.pane.tab != toolsTab || !strings.Contains(chatModel.notice, "no snapshots") {
		t.Errorf("d on a read: tab %v, notice %q", chatModel.pane.tab, chatModel.notice)
	}

	chatModel, _ = press(t, chatModel, letter('s'))
	chatModel.pane.selectedID = "s2"
	chatModel.layout(false)
	if hints := lineWith(t, plainView(chatModel), "j/k select"); strings.Contains(hints, "d changes") {
		t.Errorf("d offered for a call that changed nothing: %q", hints)
	}
	chatModel = pressAndRun(t, chatModel, letter('d'))
	if chatModel.pane.tab != toolsTab || chatModel.notice != "this call changed no files" {
		t.Errorf("d on an unchanged call: tab %v, notice %q", chatModel.pane.tab, chatModel.notice)
	}
}

func TestToolCallScopeStepsThroughChangingCalls(t *testing.T) {
	chat := &fakeChat{}
	chatModel := pressAndRun(t, snapshotsModel(t, chat), command("changes"), letter('t'), letter('t'))
	if bar := tabBar(t, chatModel); !strings.Contains(bar, "Edit api/v.go (live)") {
		t.Errorf("tool call scope starts at the newest call: %q", bar)
	}
	var visited []string
	for range 4 {
		visited = append(visited, chatModel.diffPane.scope.toolUseID)
		chatModel = pressAndRun(t, chatModel, letter('['))
	}
	if want := "[e2 e3 a1 e1]"; fmt.Sprint(visited) != want {
		t.Errorf("visited %v, want %v", visited, want)
	}
	chatModel = pressAndRun(t, chatModel, tabKey, tabKey, letter('s'), tabKey, letter(']'))
	if chatModel.diffPane.scope.toolUseID != "a1" {
		t.Fatalf("] from e1 went to %s", chatModel.diffPane.scope.toolUseID)
	}
	chatModel = pressAndRun(t, chatModel, letter(']'))
	if bar := tabBar(t, chatModel); chatModel.diffPane.scope.toolUseID != "s1" || !strings.Contains(bar, "Edit api/y.go · general-purpose: helper") {
		t.Errorf("subagent calls are no stops: %s, %q", chatModel.diffPane.scope.toolUseID, bar)
	}
}

func TestOverlapNote(t *testing.T) {
	chat := &fakeChat{}
	chatModel := pressAndRun(t, snapshotsModel(t, chat), command("changes"), letter('t'), letter('t'), letter('['))
	if chatModel.diffPane.scope.toolUseID != "e3" {
		t.Fatalf("on %s", chatModel.diffPane.scope.toolUseID)
	}
	assertContains(t, plainView(chatModel), "! overlaps with 2 other calls: may contain their changes", "  M z.ts")
	assertFits(t, chatModel, 160)
	chatModel = pressAndRun(t, chatModel, letter('['))
	assertContains(t, plainView(chatModel), "! overlaps with 1 other call:")
	chatModel = pressAndRun(t, chatModel, letter('['))
	if strings.Contains(plainView(chatModel), "overlaps with") {
		t.Errorf("e1 overlaps nothing:\n%s", plainView(chatModel))
	}

	chatModel = pressAndRun(t, chatModel, letter('t'))
	if bar := tabBar(t, chatModel); !strings.Contains(bar, "main agent") {
		t.Errorf("tab bar %q", bar)
	}
	assertContains(t, plainView(chatModel), "! steps overlap with", "  M x.go")
	chatModel = pressAndRun(t, chatModel, letter(']'))
	if bar := tabBar(t, chatModel); !strings.Contains(bar, "agent: general-purpose: helper") {
		t.Errorf("tab bar %q", bar)
	}
}

func TestStepsConflictReadsAsAdvice(t *testing.T) {
	chat := &fakeChat{}
	chatModel := snapshotsModel(t, chat)
	chat.callErrors = map[port.DiffScope]error{agentScope("a1"): &domain.StepsConflictError{Repo: "api", Paths: []string{"y.go"}}}
	chatModel = pressAndRun(t, chatModel, command("changes"), letter('t'), letter('t'), letter('t'), letter(']'))
	view := strings.Join(strings.Fields(plainView(chatModel)), " ")
	assertContains(t, view, "changes to y.go in api overlap other changes", "Step through its tool calls instead")
	if strings.Contains(view, "diff:") {
		t.Errorf("shown as an error:\n%s", view)
	}
}

func TestToolsFilterAndSubagentToggle(t *testing.T) {
	chatModel, _ := press(t, snapshotsModel(t, &fakeChat{}), command("tooluse"))
	assertContains(t, plainView(chatModel), "readme.md", "f changed only", "s with subagents")
	if strings.Contains(plainView(chatModel), "y.go") {
		t.Error("a subagent's call listed before s")
	}
	chatModel, _ = press(t, chatModel, letter('s'))
	var order []string
	for _, row := range chatModel.toolRows() {
		if row.call != nil {
			order = append(order, row.call.called.ID)
		}
	}
	if want := "[e1 r1 a1 s1 e3 s2 e2]"; fmt.Sprint(order) != want {
		t.Errorf("rows %v, want %v", order, want)
	}
	if line := lineWith(t, plainView(chatModel), "api/y.go"); !strings.Contains(line, "general-purpose") {
		t.Errorf("subagent call not labelled: %q", line)
	}
	if line := lineWith(t, chatModel.View().Content, "api/y.go"); !strings.Contains(line, "\x1b[35m") {
		t.Errorf("subagent call not coloured: %q", line)
	}
	chatModel, _ = press(t, chatModel, letter('f'))
	view := plainView(chatModel)
	assertContains(t, view, "x.go", "y.go", "w.go", "v.go", "f all calls", "s main agent only")
	assertContains(t, lineWith(t, view, "[Tools]"), "changed files only · with subagents")
	if strings.Contains(view, "readme.md") || strings.Contains(view, "go vet") {
		t.Errorf("unchanged calls listed:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, letter('s'))
	if strings.Contains(plainView(chatModel), "api/y.go") {
		t.Error("s does not take subagents' calls out")
	}
}

func TestLiveScopesReload(t *testing.T) {
	chat := changesChat()
	chatModel := snapshotsModel(t, chat)
	chat.running = 0
	chatModel = pressAndRun(t, chatModel, command("changes"))
	if !chatModel.diffPane.ticking {
		t.Error("no tick for the branch")
	}
	chatModel = applyAndRun(t, chatModel, snapshotFinished("e2", "a4"))
	if fmt.Sprint(chat.diffRequests) != "[0 0]" {
		t.Errorf("requests %v: a finished edit does not reload the branch", chat.diffRequests)
	}

	updated, cmd := chatModel.Update(liveTickMsg{})
	chatModel = updated.(model)
	if !strings.Contains(plainView(chatModel), "  M x.go") || strings.Contains(plainView(chatModel), "loading…") {
		t.Errorf("a reload hides the diff:\n%s", plainView(chatModel))
	}
	chatModel = runCmd(t, chatModel, cmd)
	if fmt.Sprint(chat.diffRequests) != "[0 0 0]" || !chatModel.diffPane.ticking {
		t.Errorf("requests %v, ticking %v", chat.diffRequests, chatModel.diffPane.ticking)
	}

	chatModel = pressAndRun(t, chatModel, letter('t'), letter('t'))
	chatModel = pressAndRun(t, chatModel, letter('['))
	updated, cmd = chatModel.Update(liveTickMsg{})
	chatModel = runCmd(t, updated.(model), cmd)
	if chatModel.diffPane.ticking {
		t.Error("ticks on a finished call")
	}
	requests := len(chat.callRequests)
	chatModel = applyAndRun(t, chatModel, finished("r1"))
	if len(chat.callRequests) != requests {
		t.Errorf("a finished call's diff reloaded: %v", chat.callRequests)
	}
}

func TestNoReloadUnderASelection(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), enterKey, letter('v'))
	chatModel = applyAndRun(t, chatModel, snapshotFinished("e9", "a9"))
	updated, cmd := chatModel.Update(liveTickMsg{})
	chatModel = runCmd(t, updated.(model), cmd)
	if fmt.Sprint(chat.diffRequests) != "[0]" || !chatModel.diffPane.review.selecting {
		t.Errorf("requests %v under a selection", chat.diffRequests)
	}
	chatModel = pressAndRun(t, chatModel, escKey)
	if fmt.Sprint(chat.diffRequests) != "[0 0]" {
		t.Errorf("requests %v: no reload once the selection ended", chat.diffRequests)
	}
	if chatModel.diffPane.linesFocused != true {
		t.Error("the reload moved focus off the lines")
	}
}

func TestReloadUnderwayWhenASelectionStartsWaits(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"))
	updated, reload := chatModel.Update(liveTickMsg{})
	chatModel = updated.(model)
	chatModel = pressAndRun(t, chatModel, enterKey, letter('v'))
	chat.diffs[0] = []domain.RenderedDiff{renderedOf("later", zTs)}
	chatModel = runCmd(t, chatModel, reload)
	if !strings.Contains(plainView(chatModel), "x.go") {
		t.Fatalf("the diff changed under the selection:\n%s", plainView(chatModel))
	}
	chatModel = pressAndRun(t, chatModel, escKey)
	if strings.Contains(plainView(chatModel), "x.go") {
		t.Errorf("not reloaded after the selection:\n%s", plainView(chatModel))
	}
}

func TestRunningTurnFollowsAndPinsUnderSelection(t *testing.T) {
	chat := changesChat()
	chat.diffs[3] = []domain.RenderedDiff{renderedOf("now", zTs)}
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"), letter('t'))
	chat.running = 3
	chatModel = applyAndRun(t, chatModel, domain.TurnStarted{Index: 3})
	if bar := tabBar(t, chatModel); !strings.Contains(bar, "turn 3 of 3 (live)") {
		t.Errorf("tab bar %q", bar)
	}
	chatModel = pressAndRun(t, chatModel, letter('['), enterKey, letter('v'))
	chatModel = pressAndRun(t, chatModel, escKey, escKey, letter(']'), enterKey, letter('v'))
	chat.running = 4
	chatModel = applyAndRun(t, chatModel, domain.TurnStarted{Index: 4})
	if chatModel.shownTurn() != 3 || chatModel.diffPane.scope.latest {
		t.Errorf("a new turn moved the selection's diff: turn %d", chatModel.shownTurn())
	}
}

func TestAgentViewShowsItsSnapshottedChanges(t *testing.T) {
	chat := &fakeChat{}
	chatModel := snapshotsModel(t, chat)
	chatModel, _ = press(t, chatModel, command("agent helper"))
	chatModel = pressAndRun(t, chatModel, command("changes"))
	if !slices.Contains(chat.callRequests, agentScope("a1")) {
		t.Fatalf("requests %v", chat.callRequests)
	}
	view := plainView(chatModel)
	if bar := lineWith(t, view, "[Changes]"); !strings.Contains(bar, "agent: general-purpose: helper") {
		t.Errorf("tab bar %q", bar)
	}
	assertContains(t, view, "  A y.go", "! steps overlap with")
	if strings.Contains(view, "own edits") || strings.Contains(view, "commands ·") {
		t.Errorf("patch-based edits shown:\n%s", view)
	}
	requests := len(chat.callRequests)
	chatModel = applyAndRun(t, chatModel, snapshotCall("a1", "s3", "Edit", editInput("y.go"), "a4"), snapshotFinished("s3", "a5"))
	if len(chat.callRequests) != requests+1 {
		t.Errorf("a finished call of the agent does not reload: %v", chat.callRequests)
	}
}

func TestCommandThatChangedFilesShowsItsLineCounts(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 160, 40),
		domain.TurnStarted{Index: 1},
		called("b1", "Bash", map[string]any{"command": "gofmt -w ."}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b1", Stats: &domain.TurnStats{FilesChanged: 2, LinesAdded: 4, LinesRemoved: 1}}},
		called("b2", "Bash", map[string]any{"command": "ls"}),
		finished("b2"),
	)
	chatModel, _ = press(t, chatModel, command("tooluse"))
	view := plainView(chatModel)
	assertContains(t, lineWith(t, view, "gofmt -w ."), "+4 −1")
	if line := lineWith(t, view, "Bash   ls"); strings.Contains(line, "+") {
		t.Errorf("a command without changes shows counts: %q", line)
	}
}
