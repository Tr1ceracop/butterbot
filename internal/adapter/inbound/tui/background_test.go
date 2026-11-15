package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func taskUpdated(toolUseID string, kind domain.TaskKind, status domain.TaskStatus) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.TaskUpdated{Task: domain.Task{ID: "task-" + toolUseID, ToolUseID: toolUseID, Kind: kind, Status: status}}}
}

func asyncLaunched(id string) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: id, Subagent: &domain.SubagentRun{Status: "async_launched"}}}
}

func backgroundAgentCall(id string) domain.ChatUpdate {
	return called(id, "Agent", map[string]any{"subagent_type": "general-purpose", "description": "refactor", "run_in_background": true})
}

func recorded(turn domain.Turn) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn}}
}

func TestTurnStartedByAgent(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}), domain.TurnStarted{Index: 2, ByAgent: true})
	if !chatModel.busy || chatModel.turn != 2 {
		t.Fatalf("busy %v, turn %d", chatModel.busy, chatModel.turn)
	}
	chatModel = apply(chatModel, recorded(domain.Turn{Index: 2, ByAgent: true, Duration: 3 * time.Second, CostUSD: 0.12,
		Stats: &domain.TurnStats{FilesChanged: 1, LinesAdded: 4, LinesRemoved: 1}}))
	line := lineWith(t, plainView(chatModel), "── turn 2")
	if !strings.Contains(line, "── turn 2 · started by agent · 3s · 1 file +4 −1 · $0.12 ──") {
		t.Errorf("line %q", line)
	}
	if chatModel.busy {
		t.Error("still busy after the turn")
	}
}

func TestBetweenTurnsLines(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.EntryAdded{Entry: domain.ChangesBetweenTurns{AfterTurn: 1, Background: true, Stats: &domain.TurnStats{FilesChanged: 2, LinesAdded: 40, LinesRemoved: 12}}},
		domain.EntryAdded{Entry: domain.ChangesBetweenTurns{AfterTurn: 3, Stats: &domain.TurnStats{FilesChanged: 1, LinesAdded: 1}}},
	)
	view := plainView(chatModel)
	if line := lineWith(t, view, "after turn 1"); !strings.Contains(line, "── background work after turn 1 · 2 files +40 −12 ──") {
		t.Errorf("line %q", line)
	}
	if line := lineWith(t, view, "between turns"); !strings.Contains(line, "── between turns 3 and 4 · 1 file +1 −0 ──") {
		t.Errorf("line %q", line)
	}
}

func betweenChat() *fakeChat {
	chat := changesChat()
	chat.between = []domain.ChangesBetweenTurns{{AfterTurn: 1, From: domain.SnapshotSet{"api": "a1"}, To: domain.SnapshotSet{"api": "a1x"}, Background: true}}
	chat.betweenDiffs = map[int][]domain.RenderedDiff{1: {renderedOf("a1x", xGo)}}
	chat.history = []domain.ChatEntry{
		domain.TurnRecorded{Turn: turn1},
		chat.between[0],
		domain.TurnRecorded{Turn: turn2},
	}
	return chat
}

func TestChangesTabStepsThroughBetweenTurns(t *testing.T) {
	chat := betweenChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), command("changes"))
	chatModel = pressAndRun(t, chatModel, letter('['))
	view := plainView(chatModel)
	if bar := lineWith(t, view, "[Changes]"); !strings.Contains(bar, "between turns 1 and 2") {
		t.Errorf("tab bar %q", bar)
	}
	if fmt.Sprint(chat.betweenRequests) != "[1]" {
		t.Errorf("between requests %v", chat.betweenRequests)
	}
	if !strings.Contains(view, "  M x.go") || strings.Contains(view, "y.go") {
		t.Errorf("between diff:\n%s", view)
	}
	if scope := chatModel.shownScope(); scope.Turn != 1 || !scope.BetweenTurns {
		t.Errorf("scope %+v", scope)
	}

	chatModel = pressAndRun(t, chatModel, letter('['))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 1 of 2") {
		t.Errorf("tab bar %q", bar)
	}
	chatModel = pressAndRun(t, chatModel, letter(']'), letter(']'))
	if bar := lineWith(t, plainView(chatModel), "[Changes]"); !strings.Contains(bar, "turn 2 of 2") || !chatModel.diffPane.scope.latest {
		t.Errorf("tab bar %q, scope %+v", bar, chatModel.diffPane.scope)
	}
	if fmt.Sprint(chat.betweenRequests) != "[1]" {
		t.Errorf("between diff not cached: %v", chat.betweenRequests)
	}
}

func TestClickingBetweenTurnsOpensItsChanges(t *testing.T) {
	chat := betweenChat()
	chatModel := resized(newTestModel(chat), 160, 40)
	chatModel = clickOn(t, chatModel, "background work after turn 1", 0)
	if !chatModel.paneHasKeys() || chatModel.pane.tab != changesTab || !chatModel.showsBetween() || chatModel.shownTurn() != 1 {
		t.Fatalf("pane %+v, scope %+v", chatModel.pane, chatModel.diffPane.scope)
	}
	assertContains(t, plainView(chatModel), "between turns 1 and 2", "  M x.go")
	if len(chat.diffRequests) != 0 || fmt.Sprint(chat.betweenRequests) != "[1]" {
		t.Errorf("requests %v, between %v", chat.diffRequests, chat.betweenRequests)
	}
}

func TestQuittingWithBackgroundTasksAsks(t *testing.T) {
	yesKey := tea.KeyPressMsg{Code: 'y', Text: "y"}
	agents := []domain.Task{{ID: "t1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}, {ID: "t2", Kind: domain.TaskSubagent, Status: domain.TaskRunning}}
	chatModel := apply(newTestModel(&fakeChat{}), domain.TasksChanged{Running: agents})
	chatModel, cmd := press(t, chatModel, command("q"))
	if cmd != nil || !strings.Contains(plainView(chatModel), "2 background agents running. Quit and stop them? y/n") {
		t.Fatalf("no confirmation:\n%s", plainView(chatModel))
	}
	chatModel, cmd = press(t, chatModel, yesKey)
	if cmd == nil {
		t.Fatal("y does not quit")
	}
	if _, quits := cmd().(tea.QuitMsg); !quits || chatModel.killOnQuit {
		t.Errorf("quits %v, kill %v: tasks alone quit with Close", quits, chatModel.killOnQuit)
	}

	mixed := apply(newTestModel(&fakeChat{}), domain.TasksChanged{Running: []domain.Task{{ID: "t3", Kind: domain.TaskCommand, Status: domain.TaskRunning}}})
	mixed, _ = press(t, mixed, command("q"))
	assertContains(t, plainView(mixed), "1 background task running. Quit and stop it? y/n")

	ended := apply(newTestModel(&fakeChat{}), domain.TasksChanged{Running: agents}, domain.TasksChanged{})
	_, cmd = press(t, ended, command("q"))
	if cmd == nil {
		t.Error("asked although no task runs")
	}
}

func TestAsyncSubagentRunsUntilItsTaskEnds(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		backgroundAgentCall("a1"),
		taskUpdated("a1", domain.TaskSubagent, domain.TaskRunning),
		asyncLaunched("a1"),
		recorded(domain.Turn{Index: 1}),
		calledBy("a1", "s1", "Read"),
		finished("s1"),
	)
	call := chatModel.transcript.calls["a1"]
	if call.status() != callRunning || statusWord(call) != "running in the background" {
		t.Errorf("status %v, word %q", call.status(), statusWord(call))
	}
	if !chatModel.animating() {
		t.Error("spinner stopped while the subagent runs")
	}
	line := lineWith(t, plainView(chatModel), "Ran 1 subagent")
	if strings.Contains(line, "⚙") {
		t.Errorf("group not running: %q", line)
	}

	chatModel = apply(chatModel, taskUpdated("a1", domain.TaskSubagent, domain.TaskCompleted))
	if call.status() != callDone || statusWord(call) != "done" {
		t.Errorf("status %v, word %q", call.status(), statusWord(call))
	}
	if chatModel.animating() {
		t.Error("spinner still turns")
	}
	failed := apply(chatModel, taskUpdated("a1", domain.TaskSubagent, domain.TaskFailed))
	if failed.transcript.calls["a1"].status() != callFailed {
		t.Error("failed task not shown failed")
	}
}

func TestFailedTurnKeepsRunningTasksCalls(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		backgroundAgentCall("a1"),
		taskUpdated("a1", domain.TaskSubagent, domain.TaskRunning),
		asyncLaunched("a1"),
		calledBy("a1", "s1", "Bash"),
		called("b1", "Bash", map[string]any{"command": "sleep 100", "run_in_background": true}),
		taskUpdated("b1", domain.TaskCommand, domain.TaskRunning),
		called("b2", "Bash", map[string]any{"command": "make"}),
		recorded(domain.Turn{Index: 1, Status: domain.TurnFailed}),
	)
	calls := chatModel.transcript.calls
	if calls["s1"].status() != callRunning || calls["a1"].status() != callRunning || calls["b1"].status() != callRunning {
		t.Errorf("running task's calls stopped: s1 %v, a1 %v, b1 %v", calls["s1"].status(), calls["a1"].status(), calls["b1"].status())
	}
	if calls["b2"].status() != callInterrupted {
		t.Errorf("b2 %v", calls["b2"].status())
	}

	chatModel = apply(chatModel, domain.AgentStopped{})
	for _, id := range []string{"a1", "s1", "b1"} {
		if status := chatModel.transcript.calls[id].status(); status != callInterrupted {
			t.Errorf("%s %v after the agent stopped", id, status)
		}
	}
	if word := statusWord(chatModel.transcript.calls["a1"]); word != "stopped" {
		t.Errorf("a1 %q", word)
	}
}

func TestHistoryTasksAreNotRunning(t *testing.T) {
	chat := &fakeChat{history: []domain.ChatEntry{
		claudeCall("a1", "Agent", map[string]any{"subagent_type": "general-purpose", "run_in_background": true}),
		domain.TaskUpdated{Task: domain.Task{ID: "t1", ToolUseID: "a1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}},
		domain.ToolFinished{ToolUseID: "a1", Subagent: &domain.SubagentRun{Status: "async_launched"}},
		claudeCall("a2", "Agent", map[string]any{"subagent_type": "Explore", "run_in_background": true}),
		domain.ToolFinished{ToolUseID: "a2", Subagent: &domain.SubagentRun{Status: "async_launched"}},
		domain.TaskUpdated{Task: domain.Task{ID: "t2", ToolUseID: "a2", Kind: domain.TaskSubagent, Status: domain.TaskCompleted, Report: "all found"}},
		domain.TurnRecorded{Turn: domain.Turn{Index: 1}},
	}}
	chatModel := newTestModel(chat)
	stopped := chatModel.transcript.calls["a1"]
	if stopped.status() != callInterrupted || statusWord(stopped) != "stopped" {
		t.Errorf("a1 %v %q", stopped.status(), statusWord(stopped))
	}
	if done := chatModel.transcript.calls["a2"]; done.status() != callDone {
		t.Errorf("a2 %v", done.status())
	}
	if chatModel.animating() {
		t.Error("history animates")
	}
}

func TestFailedTurnKeepsCallsNestedUnderARunningTask(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		backgroundAgentCall("a1"),
		taskUpdated("a1", domain.TaskSubagent, domain.TaskRunning),
		asyncLaunched("a1"),
		calledBy("a1", "s1", "Agent"),
		calledBy("s1", "s2", "Bash"),
		recorded(domain.Turn{Index: 1, Status: domain.TurnFailed}),
	)
	if status := chatModel.transcript.calls["s2"].status(); status != callRunning {
		t.Errorf("grandchild of a running task %v", status)
	}
}

func TestTasksAreKeyedByID(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		backgroundAgentCall("a1"),
		asyncLaunched("a1"),
		domain.EntryAdded{Entry: domain.TaskUpdated{Task: domain.Task{ID: "t1", ToolUseID: "a1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}}},
		domain.EntryAdded{Entry: domain.TaskUpdated{Task: domain.Task{ID: "t1", Kind: domain.TaskSubagent, Status: domain.TaskCompleted}}},
		called("b1", "Bash", map[string]any{"command": "ls"}),
		domain.EntryAdded{Entry: domain.TaskUpdated{Task: domain.Task{ID: "t2", Kind: domain.TaskCommand, Status: domain.TaskRunning}}},
	)
	if status := chatModel.transcript.calls["a1"].status(); status != callDone {
		t.Errorf("update without tool use id did not reach a1: %v", status)
	}
	if task := chatModel.transcript.calls["b1"].task; task != nil {
		t.Errorf("empty tool use id matched b1: %+v", task)
	}
	if _, indexed := chatModel.transcript.taskOfCall[""]; indexed {
		t.Error("empty tool use id indexed")
	}
}

func TestCtrlCInterruptsBackgroundTasksAndPendingMessages(t *testing.T) {
	chat := &fakeChat{}
	chatModel := apply(newTestModel(chat), domain.TasksChanged{Running: []domain.Task{{ID: "t1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}}})
	assertContains(t, plainView(chatModel), "ctrl+c interrupt")
	chatModel, _ = press(t, chatModel, ctrlC)
	if chat.interrupts != 1 {
		t.Errorf("interrupts %d with tasks running", chat.interrupts)
	}

	chatModel = apply(chatModel, domain.TasksChanged{})
	chatModel = typeText(t, chatModel, "go on")
	chatModel, _ = press(t, chatModel, enterKey, ctrlC)
	if chat.interrupts != 2 {
		t.Errorf("interrupts %d after sending", chat.interrupts)
	}
	chatModel, _ = press(t, chatModel, ctrlC)
	if chat.interrupts != 2 {
		t.Errorf("interrupts %d: the interrupt dropped the message", chat.interrupts)
	}

	chatModel = typeText(t, chatModel, "again")
	chatModel, _ = press(t, chatModel, enterKey)
	chatModel = apply(chatModel, domain.TurnStarted{Index: 1}, recorded(domain.Turn{Index: 1}))
	chatModel, _ = press(t, chatModel, ctrlC)
	if chat.interrupts != 2 || !strings.Contains(chatModel.notice, ":q quits") {
		t.Errorf("interrupts %d while idle, notice %q", chat.interrupts, chatModel.notice)
	}
}
