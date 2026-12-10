package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func (chat *fakeChat) Workspace() domain.Workspace {
	repos := chat.repos
	if repos == nil {
		repos = []domain.WorkspaceRepo{{Name: "api", Path: "/work/api"}}
	}
	return domain.Workspace{Root: "/work", Repos: repos, AgentDir: chat.agentDir}
}

func agentCall(id, agentType, description string, background bool) domain.ChatUpdate {
	return called(id, "Agent", map[string]any{"subagent_type": agentType, "description": description, "prompt": "Do " + description + ".", "run_in_background": background})
}

func agentCallBy(parent, id, agentType, description string) domain.ChatUpdate {
	call := claudeCall(id, "Agent", map[string]any{"subagent_type": agentType, "description": description, "prompt": "Do " + description + "."})
	call.ParentToolUseID = parent
	return domain.EntryAdded{Entry: call}
}

func callBy(parent, id, name string, input map[string]any) domain.ChatUpdate {
	call := claudeCall(id, name, input)
	call.ParentToolUseID = parent
	return domain.EntryAdded{Entry: call}
}

func replyBy(parent, text string) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.AgentReply{Text: text, ParentToolUseID: parent}}
}

func subagentDone(id, report string) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: id, Subagent: &domain.SubagentRun{Status: "completed", Report: report}}}
}

// header is the framed header's text, without frame and padding.
func header(chatModel model) string {
	return headerText(plainView(chatModel))
}

func headerText(view string) string {
	lines := strings.SplitN(view, "\n", 4)
	if len(lines) < 3 {
		return ""
	}
	_, framed, _ := strings.Cut(lines[2], "│")
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(framed), "│"))
}

func TestAgentHandlesAreUniqueWords(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		agentCall("a1", "Explore", "Find callers!", false),
		agentCall("a2", "Explore", "find callers", false),
		agentCall("a3", "Plan", "", false),
	)
	handles := chatModel.transcript.agentHandles()
	if handles["a1"] != "find-callers" || handles["a2"] != "find-callers-2" || handles["a3"] != "plan" {
		t.Errorf("handles %v", handles)
	}
}

func TestAgentsCommandListsAgentsToOpen(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 120, 30),
		domain.TurnStarted{Index: 1},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "main says hi"}},
		agentCall("a1", "Explore", "find callers", false),
		agentCallBy("a1", "a2", "general-purpose", "write tests"),
		replyBy("a1", "looking around"),
		callBy("a1", "g1", "Grep", map[string]any{"pattern": "Caller"}),
		finished("g1"),
		domain.ReplyStreamed{Text: "streaming main"},
	)
	if !strings.Contains(header(chatModel), "2 agents running · turn 1") {
		t.Errorf("header %q", header(chatModel))
	}
	chatModel, _ = press(t, chatModel, command("agents"))
	view := plainView(chatModel)
	assertContains(t, view, "[Agents]", "▸ ● main", "find-callers", "Explore: find callers", "    ◌ write-tests")
	if strings.Contains(view, "main says hi") {
		t.Errorf("chat shown with the list:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, letter('j'))
	if chatModel.agent != "a1" || !chatModel.pane.open {
		t.Fatalf("highlight: agent %q, pane %+v", chatModel.agent, chatModel.pane)
	}
	chatModel, _ = press(t, chatModel, enterKey)
	if chatModel.agent != "a1" || chatModel.pane.open {
		t.Fatalf("enter: agent %q, pane %+v", chatModel.agent, chatModel.pane)
	}
	view = plainView(chatModel)
	assertContains(t, view, "agent find-callers", "Explore: find callers", "running", "ran in turn 1", "Do find callers.", "looking around", "Searched 1 pattern")
	for _, absent := range []string{"main says hi", "streaming main"} {
		if strings.Contains(view, absent) {
			t.Errorf("agent view shows %q:\n%s", absent, view)
		}
	}
	chatModel, _ = press(t, chatModel, command("tooluse"))
	if call := chatModel.selectedCall(); call == nil || call.called.ID != "g1" {
		t.Errorf("Tools tab of the agent selects %+v", call)
	}
	chatModel, _ = press(t, chatModel, escKey, command("agent main"))
	if chatModel.agent != "" || !strings.Contains(plainView(chatModel), "main says hi") {
		t.Errorf(":agent main: agent %q", chatModel.agent)
	}
	chatModel, _ = press(t, chatModel, command("agent write-tests"))
	if chatModel.agent != "a2" {
		t.Errorf(":agent write-tests opens %q", chatModel.agent)
	}
	chatModel, _ = press(t, chatModel, command("agent nobody"))
	if chatModel.agent != "a2" || !strings.Contains(chatModel.notice, "no agent nobody") {
		t.Errorf("unknown agent: %q, notice %q", chatModel.agent, chatModel.notice)
	}
}

func TestCommandLineCompletesWithAGhost(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 120, 30), agentCall("a1", "Explore", "find callers", false))
	chatModel, _ = press(t, chatModel, letter(':'), letter('a'), letter('g'))
	if line := lineWith(t, plainView(chatModel), ": ag"); !strings.Contains(line, "│ : agents") {
		t.Errorf("ghost line %q", line)
	}
	if mode := lineWith(t, plainView(chatModel), "COMMAND"); !strings.Contains(mode, "tab complete") {
		t.Errorf("status %q", mode)
	}
	tab := tea.KeyPressMsg{Code: tea.KeyTab}
	chatModel, _ = press(t, chatModel, tab)
	if chatModel.command.text != "agents" {
		t.Fatalf("first tab: %q", chatModel.command.text)
	}
	chatModel, _ = press(t, chatModel, tab)
	if chatModel.command.text != "agent" {
		t.Fatalf("second tab: %q", chatModel.command.text)
	}
	chatModel, _ = press(t, chatModel, tab)
	if chatModel.command.text != "ag" {
		t.Fatalf("third tab returns to the typed text: %q", chatModel.command.text)
	}
	chatModel, _ = press(t, chatModel, letter('e'), letter('n'), letter('t'), letter(' '), letter('f'), tab, enterKey)
	if chatModel.agent != "a1" || chatModel.command.active {
		t.Errorf("agent %q, command %+v", chatModel.agent, chatModel.command)
	}
}

func TestOpenAgentThatFinishesShowsItsReport(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 120, 30), domain.TurnStarted{Index: 1}, agentCall("a1", "Explore", "find callers", false))
	chatModel, _ = press(t, chatModel, command("agent find-callers"))
	chatModel = apply(chatModel, subagentDone("a1", "Found **two** callers."))
	assertContains(t, plainView(chatModel), "Found two callers.", "done")
	if strings.Contains(header(chatModel), "running") {
		t.Errorf("header %q", header(chatModel))
	}
}

func TestAgentsAreRebuiltFromTheLog(t *testing.T) {
	chat := &fakeChat{history: []domain.ChatEntry{
		claudeCall("b1", "Agent", map[string]any{"subagent_type": "Plan", "description": "plan it", "run_in_background": true}),
		domain.TaskUpdated{Task: domain.Task{ID: "task-b1", ToolUseID: "b1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}},
	}}
	chatModel, _ := press(t, resized(newTestModel(chat), 120, 30), command("agents"), letter('a'))
	if line := lineWith(t, plainView(chatModel), "plan-it"); !strings.Contains(line, "■ plan-it") || !strings.Contains(line, "stopped") {
		t.Errorf("resumed agent row %q", line)
	}
}

func TestClickingAnAgentRowOpensIt(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 120, 30), domain.TurnStarted{Index: 1}, agentCall("a1", "Explore", "find callers", false))
	chatModel, _ = press(t, chatModel, command("agents"))
	chatModel = clickOn(t, chatModel, "find-callers", 0)
	if chatModel.agent != "a1" {
		t.Fatalf("agent %q", chatModel.agent)
	}
	chatModel, _ = press(t, chatModel, escKey)
	chatModel = clickOn(t, chatModel, "ran in turn 1", 0)
	if chatModel.agent != "" {
		t.Errorf("clicking the header does not lead back: %q", chatModel.agent)
	}
}

func agentEditsModel(t *testing.T) model {
	t.Helper()
	located := &domain.FileEdit{Path: "/work/api/notes.txt", Hunks: []domain.Hunk{{
		OldStart: 2, OldLines: 1, NewStart: 2, NewLines: 1,
		Lines: []domain.DiffLine{{Kind: domain.LineRemoved, OldNo: 2, Text: "beta"}, {Kind: domain.LineAdded, NewNo: 2, Text: "BETA"}},
	}}}
	return apply(resized(newTestModel(&fakeChat{}), 160, 40),
		domain.TurnStarted{Index: 1},
		agentCall("a1", "general-purpose", "edit notes", false),
		domain.EntryAdded{Entry: domain.SubagentIdentified{ToolUseID: "a1", AgentID: "agent-7"}},
		callBy("a1", "e1", "Edit", map[string]any{"file_path": "/work/api/notes.txt", "old_string": "beta", "new_string": "BETA"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "e1", Edit: located}},
		callBy("a1", "e2", "Edit", map[string]any{"file_path": "/work/api/notes.txt", "old_string": "gamma", "new_string": ""}),
		finished("e2"),
		callBy("a1", "x1", "Bash", map[string]any{"command": "go generate ./..."}),
		finished("x1"),
		callBy("a1", "d1", "Edit", map[string]any{"file_path": "/work/api/denied.txt", "old_string": "a", "new_string": "b"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "d1", IsError: true, NotRun: domain.NotRunDenied}},
	)
}

func TestAgentChangesListItsOwnEdits(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := press(t, agentEditsModel(t), command("agent edit-notes"))
	chatModel.chat = chat
	chatModel = pressAndRun(t, chatModel, command("changes"))
	view := plainView(chatModel)
	assertContains(t, view, "own edits", "api", "M notes.txt  ", "+1 −1", "+0 −1 ?", "commands · may have changed files", "$ $ go generate ./...", "-beta", "+BETA")
	if strings.Contains(view, "denied.txt") {
		t.Errorf("denied edit listed:\n%s", view)
	}
	if len(chat.diffRequests) != 0 {
		t.Errorf("snapshot diffs requested: %v", chat.diffRequests)
	}

	chatModel = pressAndRun(t, chatModel, letter('j'))
	assertContains(t, plainView(chatModel), "@@ location unknown @@", "-gamma")
	chatModel = pressAndRun(t, chatModel, letter('j'))
	assertContains(t, plainView(chatModel), "go generate ./...")

	chatModel = pressAndRun(t, chatModel, letter('t'))
	if !strings.Contains(chatModel.notice, "its own changes") {
		t.Errorf("t in an agent's Changes: notice %q", chatModel.notice)
	}
}

func TestCommentOnAnAgentsEditNamesTheAgent(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := press(t, agentEditsModel(t), command("agent edit-notes"))
	chatModel.chat = chat
	chatModel = pressAndRun(t, chatModel, command("changes"), enterKey, letter('c'))
	chatModel = typeText(t, chatModel, "why upper case?")
	pressAndRun(t, chatModel, enterKey)
	if len(chat.reviews) != 1 || len(chat.reviews[0]) != 1 {
		t.Fatalf("reviews %+v", chat.reviews)
	}
	comment := chat.reviews[0][0]
	if comment.Repo != "api" || comment.Path != "notes.txt" || comment.Turn != 0 {
		t.Errorf("comment %+v", comment)
	}
	if comment.Body != `On the edit of your subagent "general-purpose: edit notes" (agent ID agent-7): why upper case?` {
		t.Errorf("body %q", comment.Body)
	}
}

func TestClickingTheTranscriptBelowTheTabsHitsTheRightItem(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 160, 40),
		domain.TurnStarted{Index: 1},
		called("r1", "Read", map[string]any{"file_path": "/work/a.go"}),
		finished("r1"),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "text between"}},
		agentCall("a1", "Explore", "find callers", false),
	)
	chatModel = clickOn(t, chatModel, "Read 1 file", 0)
	if call := chatModel.selectedCall(); !chatModel.pane.open || call == nil || call.called.ID != "r1" {
		t.Errorf("pane %+v, call %+v", chatModel.pane, call)
	}
}

func TestAgentsListShowsRunningAgentsUnlessAskedForAll(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 120, 30),
		domain.TurnStarted{Index: 1},
		agentCall("a1", "Explore", "find callers", false),
		agentCallBy("a1", "a2", "general-purpose", "write tests"),
		agentCall("f1", "Plan", "plan it", false),
		subagentDone("f1", "planned"),
		agentCall("f2", "Explore", "look around", false),
		subagentDone("f2", "looked"),
	)
	chatModel, _ = press(t, chatModel, command("agents"))
	view := plainView(chatModel)
	assertContains(t, view, "active · 2 running", "find-callers", "write-tests", "2 inactive not shown", "a all")
	if strings.Contains(view, "plan-it") || strings.Contains(view, "look-around") {
		t.Fatalf("finished agents listed:\n%s", view)
	}

	chatModel, _ = press(t, chatModel, letter('a'))
	assertContains(t, plainView(chatModel), "all · 2 running", "plan-it", "look-around", "a active")
	chatModel, _ = press(t, chatModel, letter('G'), letter('x'))
	view = plainView(chatModel)
	if strings.Contains(view, "look-around") || !strings.Contains(view, "1 inactive not shown") || chatModel.agent != "" {
		t.Fatalf("x does not remove look-around and return to main (%q):\n%s", chatModel.agent, view)
	}
	chatModel, _ = press(t, chatModel, letter('g'), letter('x'))
	if chatModel.notice != "the main agent stays" {
		t.Errorf("x on main: notice %q", chatModel.notice)
	}
	chatModel, _ = press(t, chatModel, letter('j'), letter('x'))
	if chatModel.notice != "the agent is still active" || !strings.Contains(plainView(chatModel), "find-callers") {
		t.Errorf("x on a running agent: notice %q", chatModel.notice)
	}

	chatModel, _ = press(t, chatModel, escKey, command("agent look-around"))
	if chatModel.agent != "f2" {
		t.Fatalf(":agent reaches a hidden agent: %q", chatModel.agent)
	}
	chatModel, _ = press(t, chatModel, command("agents"))
	if !strings.Contains(lineWith(t, plainView(chatModel), "Explore: look around"), "▸") {
		t.Errorf("the agent shown is not listed:\n%s", plainView(chatModel))
	}
}

func TestAgentsTabSwitchesAgentsBesideTheChat(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 160, 40),
		domain.TurnStarted{Index: 1},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "main says hi"}},
		agentCall("a1", "Explore", "find callers", false),
		replyBy("a1", "looking around"),
	)
	chatModel, _ = press(t, chatModel, command("agents"))
	assertContains(t, plainView(chatModel), "main says hi", "[Agents]", "▸ ● main")
	chatModel, _ = press(t, chatModel, letter('j'))
	view := plainView(chatModel)
	assertContains(t, view, "looking around")
	if !strings.Contains(lineWith(t, view, "Explore: find callers  "), "▸") {
		t.Errorf("highlight does not follow:\n%s", view)
	}
	if strings.Contains(view, "main says hi") {
		t.Errorf("highlighting does not switch the chat:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, escKey)
	if chatModel.agent != "a1" || chatModel.pane.open {
		t.Errorf("esc: agent %q, pane %+v", chatModel.agent, chatModel.pane)
	}
	chatModel = wheelAt(t, pressed(t, chatModel, command("agents")), 100, 6, tea.MouseWheelUp)
	if chatModel.agent != "" {
		t.Errorf("wheel up: agent %q", chatModel.agent)
	}
}

func pressed(t *testing.T, chatModel model, keys ...tea.KeyPressMsg) model {
	t.Helper()
	chatModel, _ = press(t, chatModel, keys...)
	return chatModel
}

func TestAgentsTabOnlyWithSubagents(t *testing.T) {
	chatModel := resized(newTestModel(&fakeChat{}), 160, 40)
	chatModel, _ = press(t, chatModel, command("agents"))
	if chatModel.pane.open || chatModel.notice != "no subagents yet" {
		t.Errorf(":agents without subagents: pane %+v, notice %q", chatModel.pane, chatModel.notice)
	}
	tab := tea.KeyPressMsg{Code: tea.KeyTab}
	chatModel, _ = press(t, chatModel, command("tooluse"), tab)
	if strings.Contains(plainView(chatModel), "Agents") {
		t.Errorf("agents tab without subagents:\n%s", plainView(chatModel))
	}
	chatModel, _ = press(t, chatModel, tab)
	if chatModel.pane.tab != toolsTab {
		t.Errorf("tab from changes goes to %v", chatModel.pane.tab)
	}

	chatModel = apply(chatModel, agentCall("a1", "Explore", "find callers", false))
	chatModel, _ = press(t, chatModel, tab, tab)
	if chatModel.pane.tab != agentsTab || !strings.Contains(plainView(chatModel), "[Agents]") {
		t.Errorf("tab, tab: tab %v", chatModel.pane.tab)
	}
	chatModel, _ = press(t, chatModel, tab)
	if chatModel.pane.tab != toolsTab {
		t.Errorf("tab from agents goes to %v", chatModel.pane.tab)
	}
	chatModel = clickOn(t, chatModel, "Agents", 80)
	if chatModel.pane.tab != agentsTab {
		t.Errorf("clicking the label opens %v", chatModel.pane.tab)
	}
}

func TestAgentViewIsReadOnly(t *testing.T) {
	chat := &fakeChat{}
	chatModel := apply(resized(newTestModel(chat), 120, 30),
		domain.TurnStarted{Index: 1},
		agentCall("a1", "Explore", "find callers", false),
	)
	chatModel = typeText(t, chatModel, "draft for main")
	chatModel, _ = press(t, chatModel, command("agent find-callers"))
	if chatModel.inserting {
		t.Error("still inserting in the agent's view")
	}
	view := plainView(chatModel)
	assertContains(t, view, "Read-only: comments on changes go to the main agent", "j/k scroll")
	if strings.Contains(view, "draft for main") {
		t.Errorf("agent view shows the main input:\n%s", view)
	}
	chatModel, _ = press(t, chatModel, letter('i'), letter('x'), enterKey)
	updated, _ := chatModel.Update(tea.PasteMsg{Content: "pasted"})
	chatModel = updated.(model)
	if chatModel.inserting || len(chat.sent) != 0 || chatModel.input.Value() != "draft for main" {
		t.Errorf("inserting %v, sent %q, input %q", chatModel.inserting, chat.sent, chatModel.input.Value())
	}
	chatModel, _ = press(t, chatModel, command("agent main"))
	if !strings.Contains(plainView(chatModel), "draft for main") {
		t.Errorf("main view lost its draft:\n%s", plainView(chatModel))
	}
}

var worktreeScope = port.DiffScope{Kind: port.ScopeWorktree, Agent: "w1"}

// worktreeAgentModel runs a subagent in a worktree of its own.
func worktreeAgentModel(t *testing.T, chat *fakeChat) model {
	t.Helper()
	chat.callDiffs = map[port.DiffScope][]domain.RenderedDiff{worktreeScope: {renderedOf("wt1", xGo)}}
	worktree := &domain.AgentWorktree{Path: "/work/api/.claude/worktrees/agent-a9", Branch: "worktree-agent-a9"}
	chatModel := apply(resized(newTestModel(chat), 160, 40),
		domain.TurnStarted{Index: 1},
		called("w1", "Agent", map[string]any{"subagent_type": "general-purpose", "description": "isolated fix", "prompt": "Fix.", "isolation": "worktree"}),
		domain.EntryAdded{Entry: domain.SubagentIdentified{ToolUseID: "w1", AgentID: "a9", Worktree: worktree}},
	)
	chatModel, _ = press(t, chatModel, command("agent isolated-fix"))
	return chatModel
}

func TestWorktreeAgentShowsItsWorktreesDiff(t *testing.T) {
	chat := &fakeChat{}
	chatModel := worktreeAgentModel(t, chat)
	assertContains(t, plainView(chatModel), "own worktree · branch worktree-agent-a9")
	chatModel = pressAndRun(t, chatModel, command("changes"))
	assertContains(t, plainView(chatModel), "worktree · worktree-agent-a9 (live)", "M x.go", "+new")
	if len(chat.callRequests) == 0 || chat.callRequests[len(chat.callRequests)-1] != worktreeScope {
		t.Errorf("requests %+v", chat.callRequests)
	}

	chatModel = pressAndRun(t, chatModel, enterKey, letter('j'), letter('c'))
	chatModel = typeText(t, chatModel, "why?")
	pressAndRun(t, chatModel, enterKey)
	if len(chat.reviews) != 1 {
		t.Fatalf("reviews %+v", chat.reviews)
	}
	want := `On the edit of your subagent "general-purpose: isolated fix" (agent ID a9) in its worktree /work/api/.claude/worktrees/agent-a9 (branch worktree-agent-a9), not merged into the workspace: why?`
	if body := chat.reviews[0][0].Body; body != want {
		t.Errorf("body %q", body)
	}
}

func TestWorktreeAgentWithoutChangesHadItsWorktreeRemoved(t *testing.T) {
	chat := &fakeChat{}
	chatModel := worktreeAgentModel(t, chat)
	chatModel = apply(chatModel, subagentDone("w1", "nothing to do"))
	assertContains(t, plainView(chatModel), "own worktree · removed, no changes")
	chatModel = pressAndRun(t, chatModel, command("changes"))
	assertContains(t, plainView(chatModel), "The subagent changed no files: its worktree was removed.")
}

func TestWorktreeAgentWhoseWorktreeIsGone(t *testing.T) {
	chat := &fakeChat{callErrors: map[port.DiffScope]error{worktreeScope: fmt.Errorf("x: %w", domain.ErrNoWorktree)}}
	chatModel := worktreeAgentModel(t, chat)
	chatModel = pressAndRun(t, chatModel, command("changes"))
	assertContains(t, plainView(chatModel), "The subagent's worktree is gone")
}
