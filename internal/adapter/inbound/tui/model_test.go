package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/claudecode"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type fakeChat struct {
	port.ChatSession
	history    []domain.ChatEntry
	turns      []domain.Turn
	sent       []string
	interrupts int
	answers    map[string]domain.PermissionDecision
	changes    []domain.FileChange
	rendered   domain.RenderedDiff
	renderErr  error
	// cannotInterrupt takes the Interrupt capability away.
	cannotInterrupt bool
	// agentDir is where the agent runs; "" is the workspace root.
	agentDir string

	// running is the turn under way, 0 for none.
	running int
	// diffs hold the branch's (0) and turns' diffs by turn; callDiffs the
	// tool call and agent scopes' by scope.
	diffs        map[int][]domain.RenderedDiff
	diffErrors   map[int]error
	diffRequests []int
	callDiffs    map[port.DiffScope][]domain.RenderedDiff
	callErrors   map[port.DiffScope]error
	callRequests []port.DiffScope
	hostViews    []string
	// workspaceRoot holds the repos FilePath resolves files in.
	workspaceRoot string
	reviews       [][]domain.ReviewComment
	models        []domain.AgentModel
	modelsLoads   int
	modelsSet     []string
	mcpServers    []domain.MCPServer
	mcpLoads      int
	reconnected   []string
	reloads       int
	signIns       []string
	signIn        domain.MCPSignIn
	redirects     []string
	sessionID     string
	// repos replaces the workspace's one repo, api.
	repos []domain.WorkspaceRepo
}

func (chat *fakeChat) RenderChange(_ context.Context, change domain.FileChange) (domain.RenderedDiff, error) {
	chat.changes = append(chat.changes, change)
	return chat.rendered, chat.renderErr
}

func (chat *fakeChat) Capabilities() domain.AgentCapabilities {
	return domain.AgentCapabilities{Resume: true, PermissionPrompts: true, Interrupt: !chat.cannotInterrupt, ModelChoice: true, MCPServers: true}
}

func (chat *fakeChat) Models(context.Context) ([]domain.AgentModel, error) {
	chat.modelsLoads++
	return chat.models, nil
}

func (chat *fakeChat) MCPServers(context.Context) ([]domain.MCPServer, error) {
	chat.mcpLoads++
	return chat.mcpServers, nil
}

func (chat *fakeChat) ReconnectMCPServer(_ context.Context, name string) error {
	chat.reconnected = append(chat.reconnected, name)
	chat.connect(name)
	return nil
}

func (chat *fakeChat) ReloadMCPServers(context.Context) ([]domain.MCPServer, error) {
	chat.reloads++
	for _, server := range chat.mcpServers {
		chat.connect(server.Name)
	}
	return chat.mcpServers, nil
}

func (chat *fakeChat) connect(name string) {
	for index := range chat.mcpServers {
		if chat.mcpServers[index].Name == name {
			chat.mcpServers[index].Status = domain.MCPConnected
		}
	}
}

func (chat *fakeChat) SignInMCPServer(_ context.Context, name string) (domain.MCPSignIn, error) {
	chat.signIns = append(chat.signIns, name)
	return chat.signIn, nil
}

func (chat *fakeChat) FinishMCPSignIn(_ context.Context, name, redirectURL string) error {
	chat.redirects = append(chat.redirects, name+" "+redirectURL)
	chat.connect(name)
	return nil
}

func (chat *fakeChat) SetModel(_ context.Context, name string) (domain.AgentModel, error) {
	chosen, found := domain.FindModel(chat.models, name)
	if !found {
		return domain.AgentModel{}, fmt.Errorf("Model '%s' not found", name)
	}
	chat.modelsSet = append(chat.modelsSet, chosen.ID)
	return chosen, nil
}

func (chat *fakeChat) SessionID() string           { return chat.sessionID }
func (chat *fakeChat) History() []domain.ChatEntry { return chat.history }
func (chat *fakeChat) Turns() []domain.Turn        { return chat.turns }
func (chat *fakeChat) RunningTurn() int            { return chat.running }
func (chat *fakeChat) Send(_ context.Context, text string) error {
	chat.sent = append(chat.sent, text)
	return nil
}
func (chat *fakeChat) Interrupt(context.Context) error {
	chat.interrupts++
	return nil
}
func (chat *fakeChat) AnswerPermission(_ context.Context, requestID string, decision domain.PermissionDecision) error {
	if chat.answers == nil {
		chat.answers = map[string]domain.PermissionDecision{}
	}
	chat.answers[requestID] = decision
	return nil
}

func newTestModel(chat *fakeChat) model {
	chatModel := newModel(context.Background(), chat, Options{Name: "work", Branch: "main", RootDir: "/work"})
	// runCmd runs every command it gets, ticks included: they must not wait.
	chatModel.liveInterval = 0
	chatModel.mcpPollInterval = 0
	updated, _ := chatModel.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	return updated.(model)
}

// commandCode marks a key that stands for a whole command line, see command.
const commandCode = -1

// command is a key press list entry that press expands into ":", the
// line and enter.
func command(line string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: commandCode, Text: line}
}

func expandCommands(keys []tea.KeyPressMsg) []tea.KeyPressMsg {
	var expanded []tea.KeyPressMsg
	for _, key := range keys {
		if key.Code != commandCode {
			expanded = append(expanded, key)
			continue
		}
		expanded = append(expanded, letter(':'))
		for _, character := range key.Text {
			expanded = append(expanded, letter(character))
		}
		expanded = append(expanded, enterKey)
	}
	return expanded
}

func press(t *testing.T, chatModel model, keys ...tea.KeyPressMsg) (model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, key := range expandCommands(keys) {
		var updated tea.Model
		updated, cmd = chatModel.Update(key)
		chatModel = updated.(model)
	}
	return chatModel, cmd
}

// typeText types into the editor in focus in insert mode and returns to
// normal mode, where enter sends.
func typeText(t *testing.T, chatModel model, text string) model {
	t.Helper()
	if !chatModel.inserting {
		chatModel, _ = press(t, chatModel, letter('i'))
	}
	for _, character := range text {
		chatModel, _ = press(t, chatModel, tea.KeyPressMsg{Code: character, Text: string(character)})
	}
	chatModel, _ = press(t, chatModel, escKey)
	return chatModel
}

func apply(chatModel model, updates ...domain.ChatUpdate) model {
	for _, update := range updates {
		updated, _ := chatModel.Update(updateMsg{update: update})
		chatModel = updated.(model)
	}
	return chatModel
}

func plainView(chatModel model) string {
	return stripANSI(chatModel.View().Content)
}

func stripANSI(text string) string {
	var plain strings.Builder
	for index := 0; index < len(text); index++ {
		if text[index] == 0x1b {
			for index < len(text) && !(text[index] >= 'a' && text[index] <= 'z' || text[index] >= 'A' && text[index] <= 'Z') {
				index++
			}
			continue
		}
		plain.WriteByte(text[index])
	}
	return plain.String()
}

var (
	enterKey = tea.KeyPressMsg{Code: tea.KeyEnter}
	escKey   = tea.KeyPressMsg{Code: tea.KeyEscape}
	ctrlC    = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
)

func TestEnterInInsertModeIsANewline(t *testing.T) {
	chat := &fakeChat{}
	chatModel := newTestModel(chat)
	if lineWith(t, plainView(chatModel), "NORMAL") == "" {
		t.Fatal("does not start in normal mode")
	}
	chatModel, _ = press(t, chatModel, letter('i'), letter('a'), enterKey, letter('b'))
	if !strings.Contains(plainView(chatModel), "INSERT") || len(chat.sent) != 0 {
		t.Fatalf("insert mode: sent %q\n%s", chat.sent, plainView(chatModel))
	}
	chatModel, _ = press(t, chatModel, escKey, enterKey)
	if len(chat.sent) != 1 || chat.sent[0] != "a\nb" {
		t.Errorf("sent %q", chat.sent)
	}
}

func TestNormalModeEditsTheInput(t *testing.T) {
	for _, test := range []struct {
		name string
		keys string
		want string
	}{
		{"A appends", "Ax", "one two\nthreex"},
		{"I inserts at the start", "Ix", "one two\nxthree"},
		{"o opens a line below", "ox", "one two\nthree\nx"},
		{"O opens a line above", "Ox", "one two\nx\nthree"},
		{"dd deletes the line", "dd", "one two"},
		{"gg then D cuts the first line", "ggD", "\nthree"},
		{"0 then x deletes a character", "0x", "one two\nhree"},
		{"gg w a inserts after a word", "gg0wix", "one xtwo\nthree"},
		{"$ then a appends", "gg$ax", "one twox\nthree"},
	} {
		t.Run(test.name, func(t *testing.T) {
			chatModel := typeText(t, newTestModel(&fakeChat{}), "one two")
			chatModel, _ = press(t, chatModel, letter('o'))
			chatModel = typeText(t, chatModel, "three")
			for _, character := range test.keys {
				chatModel, _ = press(t, chatModel, letter(character))
			}
			if got := chatModel.input.Value(); got != test.want {
				t.Errorf("input %q, want %q", got, test.want)
			}
		})
	}
}

func TestKPastTheInputsTopScrollsTheChat(t *testing.T) {
	chatModel := resized(newTestModel(&fakeChat{}), 80, 20)
	for index := range 30 {
		chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.AgentReply{Text: fmt.Sprintf("reply %d", index)}})
	}
	chatModel = typeText(t, chatModel, "a")
	chatModel, _ = press(t, chatModel, letter('o'))
	chatModel = typeText(t, chatModel, "b")
	chatModel, _ = press(t, chatModel, letter('k'))
	if chatModel.scrolling || chatModel.input.Line() != 0 {
		t.Fatalf("k moves up in the input first: scrolling %v, line %d", chatModel.scrolling, chatModel.input.Line())
	}
	chatModel, _ = press(t, chatModel, letter('k'), letter('k'))
	if !chatModel.scrolling || chatModel.viewport.AtBottom() || !strings.Contains(plainView(chatModel), "SCROLL") {
		t.Fatalf("k at the top does not scroll: scrolling %v", chatModel.scrolling)
	}
	chatModel, _ = press(t, chatModel, letter('j'))
	if !chatModel.scrolling {
		t.Fatal("j left scrolling before the chat's end")
	}
	chatModel, _ = press(t, chatModel, letter('j'))
	if !chatModel.viewport.AtBottom() {
		t.Fatal("j does not scroll down")
	}
	chatModel, _ = press(t, chatModel, letter('j'))
	if chatModel.scrolling {
		t.Fatal("j at the chat's end does not return to the input")
	}
	chatModel, _ = press(t, chatModel, letter('j'))
	if chatModel.input.Line() != 1 {
		t.Errorf("j moves down in the input: line %d", chatModel.input.Line())
	}
}

func TestSendsInputOnEnter(t *testing.T) {
	chat := &fakeChat{}
	chatModel := typeText(t, newTestModel(chat), "fix it")
	chatModel, _ = press(t, chatModel, enterKey)
	if len(chat.sent) != 1 || chat.sent[0] != "fix it" {
		t.Errorf("sent %q", chat.sent)
	}
	if chatModel.input.Value() != "" {
		t.Errorf("input not cleared: %q", chatModel.input.Value())
	}
	press(t, chatModel, enterKey)
	if len(chat.sent) != 1 {
		t.Error("empty input sent")
	}
}

func TestShowsTheConversation(t *testing.T) {
	chat := &fakeChat{history: []domain.ChatEntry{domain.UserText{Text: "earlier question"}}}
	chatModel := newTestModel(chat)
	chatModel = apply(chatModel,
		domain.SessionBound{SessionID: "23f19692-c2ab", Model: "haiku"},
		domain.EntryAdded{Entry: domain.UserText{Text: "run the tests"}},
		domain.TurnStarted{Index: 1},
		domain.EntryAdded{Entry: claudeCall("t1", "Bash", map[string]any{"command": "go test /work/api/..."})},
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "t1", Output: "ok\nok\nok"}},
		domain.ReplyStreamed{Text: "All "},
		domain.ReplyStreamed{Text: "tests "},
	)
	view := plainView(chatModel)
	for _, want := range []string{"earlier question", "┃ run the tests", "⚙ Ran 1 command", "▸", "All tests", "work · main · haiku", "23f19692", "ctrl+c interrupt"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	if header := headerText(view); !strings.HasSuffix(header, "turn 1") {
		t.Errorf("header %q", header)
	}
	lineWith(t, view, "working")

	chatModel = apply(chatModel,
		domain.EntryAdded{Entry: domain.AgentReply{Text: "All tests pass."}},
		domain.EntryAdded{Entry: domain.TurnRecorded{Turn: domain.Turn{Index: 1, Duration: 2 * time.Second, CostUSD: 0.04, Stats: &domain.TurnStats{FilesChanged: 2, LinesAdded: 12, LinesRemoved: 4}}}},
	)
	view = plainView(chatModel)
	if strings.Count(view, "All tests") != 1 || !strings.Contains(view, "All tests pass.") {
		t.Errorf("streamed text not replaced by the reply:\n%s", view)
	}
	if !strings.Contains(view, "── turn 1 · 2s · 2 files +12 −4 · $0.04 ──") || !strings.Contains(view, "turn 1 · idle") {
		t.Errorf("turn not closed:\n%s", view)
	}
}

var fixTypoRequest = func() domain.PermissionRequested {
	request := claudeRequest("p1", "Edit", map[string]any{"file_path": "/work/a.go", "old_string": "teh", "new_string": "the"})
	request.Description = "Fix the typo"
	return request
}()

func TestPermissionPrompt(t *testing.T) {
	chat := &fakeChat{}
	chatModel := apply(newTestModel(chat),
		domain.TurnStarted{Index: 1},
		domain.PermissionAsked{Request: fixTypoRequest},
		domain.PermissionAsked{Request: claudeRequest("p2", "Bash", map[string]any{"command": "rm -rf build"})},
	)
	view := plainView(chatModel)
	for _, want := range []string{"Allow Edit?", "Fix the typo", "- teh", "+ the", "y allow · n deny · 1 more waiting"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}

	chatModel, _ = press(t, chatModel, letter('y'), letter('n'))
	if !chat.answers["p1"].Allow || chat.answers["p2"].Allow || len(chatModel.permissions) != 0 {
		t.Errorf("answers %+v, open %d", chat.answers, len(chatModel.permissions))
	}
	if strings.Contains(plainView(chatModel), "Allow") {
		t.Error("prompt still shown")
	}
}

func TestCtrlCInterruptsAndColonQQuits(t *testing.T) {
	chat := &fakeChat{}
	chatModel := newTestModel(chat)
	chatModel, _ = press(t, chatModel, ctrlC)
	if chat.interrupts != 0 {
		t.Error("interrupted while idle")
	}
	chatModel = apply(chatModel, domain.TurnStarted{Index: 1})
	chatModel, _ = press(t, chatModel, ctrlC)
	if chat.interrupts != 1 {
		t.Errorf("interrupts %d", chat.interrupts)
	}

	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.TurnRecorded{Turn: domain.Turn{Index: 1, Status: domain.TurnFailed}}})

	chatModel = typeText(t, chatModel, "draft")
	chatModel, cmd := press(t, chatModel, ctrlC)
	if cmd != nil || chatModel.input.Value() != "" {
		t.Error("ctrl+c with input should only clear it")
	}
	for _, quit := range []string{"q", "quit"} {
		_, cmd = press(t, chatModel, command(quit))
		if cmd == nil {
			t.Fatalf(":%s does not quit", quit)
		}
		if _, quits := cmd().(tea.QuitMsg); !quits {
			t.Errorf(":%s does not quit", quit)
		}
	}
}

func TestQuittingDuringATurnAsksBeforeKillingTheAgent(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	chatModel = apply(chatModel, domain.TurnStarted{Index: 1})
	yesKey := tea.KeyPressMsg{Code: 'y', Text: "y"}
	noKey := tea.KeyPressMsg{Code: 'n', Text: "n"}

	chatModel, cmd := press(t, chatModel, command("q"))
	if cmd != nil || !strings.Contains(plainView(chatModel), "A turn is running. Quit and stop the agent? y/n") {
		t.Fatalf("no confirmation:\n%s", plainView(chatModel))
	}
	chatModel, cmd = press(t, chatModel, noKey)
	if cmd != nil || chatModel.confirmingQuit || chatModel.killOnQuit {
		t.Error("n did not keep the chat")
	}
	if strings.Contains(plainView(chatModel), "Quit and stop the agent") {
		t.Error("prompt still shown after n")
	}

	chatModel, _ = press(t, chatModel, command("quit"))
	chatModel, cmd = press(t, chatModel, yesKey)
	if cmd == nil {
		t.Fatal("y does not quit")
	}
	if _, quits := cmd().(tea.QuitMsg); !quits {
		t.Error("y does not quit")
	}
	if !chatModel.killOnQuit {
		t.Error("y does not kill the agent")
	}
}

func TestAgentStopped(t *testing.T) {
	chat := &fakeChat{}
	chatModel := apply(newTestModel(chat), domain.AgentStopped{Err: errors.New("exit status 1")})
	chatModel = typeText(t, chatModel, "hello")
	chatModel, _ = press(t, chatModel, enterKey)
	if len(chat.sent) != 0 {
		t.Error("sent to a stopped agent")
	}
	view := plainView(chatModel)
	if !strings.Contains(view, "the agent stopped: exit status 1") || !strings.Contains(view, "stopped") || !strings.Contains(view, ":q quit") {
		t.Errorf("view:\n%s", view)
	}
}

func TestCommentCard(t *testing.T) {
	comment := domain.ReviewComment{ID: "c1-1", Repo: "api", Path: "x.go", Turn: 2, Body: "Why this?", Excerpt: []domain.DiffLine{
		{Kind: domain.LineRemoved, OldNo: 4, Text: "old"},
		{Kind: domain.LineAdded, NewNo: 4, Text: "new"},
	}}
	card := stripANSI(renderCommentCard(comment, 60))
	for _, want := range []string{"api/x.go:4 (turn 2)", "-   4 old", "+   4 new", "Why this?"} {
		if !strings.Contains(card, want) {
			t.Errorf("card lacks %q:\n%s", want, card)
		}
	}
	if width := lipgloss.Width(card); width > 60 {
		t.Errorf("card %d wide", width)
	}
}

// claudeCall is a Claude Code tool call as its adapter describes it.
func claudeCall(id, name string, input map[string]any) domain.ToolCalled {
	return domain.ToolCalled{ID: id, Name: name, Input: input, Action: claudecode.DescribeTool(name, input)}
}

func claudeRequest(requestID, name string, input map[string]any) domain.PermissionRequested {
	return domain.PermissionRequested{RequestID: requestID, Tool: name, Input: input, Action: claudecode.DescribeTool(name, input)}
}

func called(id, name string, input map[string]any) domain.ChatUpdate {
	return domain.EntryAdded{Entry: claudeCall(id, name, input)}
}

func calledBy(parent, id, name string) domain.ChatUpdate {
	call := claudeCall(id, name, nil)
	call.ParentToolUseID = parent
	return domain.EntryAdded{Entry: call}
}

func finished(id string) domain.ChatUpdate {
	return domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: id}}
}

func lineWith(t *testing.T, view, part string) string {
	t.Helper()
	for line := range strings.SplitSeq(view, "\n") {
		if strings.Contains(line, part) {
			return line
		}
	}
	t.Fatalf("no line with %q:\n%s", part, view)
	return ""
}

func TestToolCallsFormGroupsBetweenTexts(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		called("r1", "Read", nil), called("r2", "Read", nil), called("e1", "Edit", nil),
		called("b1", "Bash", nil), called("g1", "Grep", nil), called("g2", "Glob", nil),
		finished("r1"), finished("r2"), finished("e1"), finished("b1"), finished("g1"), finished("g2"),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "Looked around."}},
		called("m1", "mcp__atlassian__getJiraIssue", nil), called("m2", "mcp__atlassian__search", nil),
		called("m3", "mcp__atlassian__fetch", nil), called("w1", "Write", nil), called("x1", "ToolSearch", nil),
		finished("m1"), finished("m2"), finished("m3"), finished("w1"), finished("x1"),
	)
	view := plainView(chatModel)
	first := lineWith(t, view, "Read 2 files, edited 1, ran 1 command, searched 2 patterns")
	if !strings.HasSuffix(strings.TrimSpace(first), "▸") {
		t.Errorf("no hint: %q", first)
	}
	lineWith(t, view, "⚙ 3 calls to atlassian, wrote 1 file, used ToolSearch")
	if strings.Count(view, "⚙") != 2 {
		t.Errorf("want two groups:\n%s", view)
	}
}

func TestGroupMarkers(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		called("b1", "Bash", nil), called("b2", "Bash", nil), called("e1", "Edit", nil),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b1", IsError: true}},
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "e1", IsError: true, NotRun: domain.NotRunDenied}},
	)
	running := lineWith(t, plainView(chatModel), "Ran 2 commands")
	if strings.Contains(running, "⚙") || !strings.Contains(running, "✗") || !strings.Contains(running, "⊘") || strings.Contains(running, "■") {
		t.Errorf("running group: %q", running)
	}
	if !chatModel.spinning {
		t.Error("spinner not started")
	}

	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.TurnRecorded{Turn: domain.Turn{Index: 1, Status: domain.TurnFailed}}})
	view := plainView(chatModel)
	stopped := lineWith(t, view, "Ran 2 commands")
	if !strings.Contains(stopped, "⚙") || !strings.Contains(stopped, "✗ ⊘ ■") {
		t.Errorf("stopped group: %q", stopped)
	}
	lineWith(t, view, "── turn 1 stopped ──")
	if strings.Contains(view, "turn 1 · 0s") {
		t.Errorf("stopped turn with stats:\n%s", view)
	}
}

func TestInterruptedResultMarksGroup(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		called("b1", "Bash", nil),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b1", IsError: true, NotRun: domain.NotRunInterrupted}},
	)
	if line := lineWith(t, plainView(chatModel), "Ran 1 command"); !strings.Contains(line, "■") || strings.Contains(line, "✗") {
		t.Errorf("line %q", line)
	}
}

func TestSubagentsFoldIntoTheirCall(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		called("a1", "Agent", map[string]any{"subagent_type": "Explore", "description": "look"}),
		called("a2", "Task", map[string]any{"subagent_type": "Explore"}),
		called("r1", "Read", nil),
		calledBy("a1", "s1", "Bash"), calledBy("a1", "s2", "Read"), calledBy("a2", "s3", "Grep"),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "subagent thoughts", ParentToolUseID: "a1"}},
		finished("s1"), finished("r1"),
	)
	view := plainView(chatModel)
	line := lineWith(t, view, "Ran 2 subagents (Explore, 3 calls), read 1 file")
	if strings.Contains(line, "⚙") || strings.Contains(view, "subagent thoughts") || strings.Contains(view, "Ran 1 command") {
		t.Errorf("subagent leaked into the chat:\n%s", view)
	}

	chatModel = apply(chatModel,
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "s2", IsError: true, NotRun: domain.NotRunDenied}},
		finished("s3"), finished("a1"), finished("a2"),
	)
	line = lineWith(t, plainView(chatModel), "Ran 2 subagents (Explore), read 1 file")
	if !strings.Contains(line, "⚙") || !strings.Contains(line, "⊘") {
		t.Errorf("finished subagents: %q", line)
	}
}

func TestBackgroundSubagentKeepsGroupRunning(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		called("a1", "Agent", map[string]any{"subagent_type": "general-purpose", "run_in_background": true}),
		finished("a1"),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "Started it."}},
		calledBy("a1", "s1", "Bash"),
		calledBy("unknown", "s2", "Bash"),
	)
	line := lineWith(t, plainView(chatModel), "Ran 1 subagent (general-purpose, 1 call)")
	if strings.Contains(line, "⚙") {
		t.Errorf("line %q", line)
	}
}

func TestResumedOpenCallsAreStopped(t *testing.T) {
	chat := &fakeChat{
		history: []domain.ChatEntry{claudeCall("b1", "Bash", nil)},
		turns:   []domain.Turn{{Index: 4}},
	}
	view := plainView(newTestModel(chat))
	if line := lineWith(t, view, "Ran 1 command"); !strings.Contains(line, "⚙") || !strings.Contains(line, "■") {
		t.Errorf("line %q", line)
	}
	header := headerText(view)
	if !strings.HasPrefix(header, "work · main") || !strings.HasSuffix(header, "turn 4 · idle") || strings.Contains(header, "haiku") {
		t.Errorf("header %q", header)
	}
}

func TestHeaderStates(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.SessionBound{SessionID: "s", Model: "haiku-5-5"},
		domain.TurnStarted{Index: 2},
		domain.ThinkingStreamed{Text: "hm"},
	)
	view := plainView(chatModel)
	header := headerText(view)
	if !strings.Contains(header, "work · main · haiku-5-5") || !strings.HasSuffix(header, "turn 2") {
		t.Errorf("header %q", header)
	}
	if line := lineWith(t, view, "thinking"); strings.Contains(line, "turn 2") {
		t.Errorf("thinking shown in the header, not the chat: %q", line)
	}
	chatModel = apply(chatModel, called("b1", "Bash", map[string]any{"command": "ls"}))
	view = plainView(chatModel)
	if strings.Contains(view, "thinking") || !strings.Contains(view, "working") {
		t.Errorf("the agent calls a tool but still thinks:\n%s", view)
	}
	chatModel = apply(chatModel, domain.PermissionAsked{Request: domain.PermissionRequested{RequestID: "p", Tool: "Bash"}})
	view = plainView(chatModel)
	if header := headerText(view); !strings.HasSuffix(header, "waiting for permission") {
		t.Errorf("header %q", header)
	}
	if status := lineWith(t, view, "y allow · n deny · ctrl+c interrupt"); strings.Contains(status, "enter send") {
		t.Errorf("status %q", status)
	}
	if width := lipgloss.Width(strings.SplitN(chatModel.View().Content, "\n", 2)[0]); width != 80 {
		t.Errorf("header %d wide", width)
	}
}

// Another agent's tools show by their kinds, whatever their names.
func TestToolsShowByKindNotName(t *testing.T) {
	chatModel := apply(newTestModel(&fakeChat{}),
		domain.TurnStarted{Index: 1},
		domain.EntryAdded{Entry: domain.ToolCalled{ID: "s1", Name: "shell", Action: domain.ToolAction{
			Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "make test"},
		}}},
		domain.EntryAdded{Entry: domain.ToolCalled{ID: "s2", Name: "apply_patch", Action: domain.ToolAction{
			Kind: domain.ToolEdit, Path: "/work/a.go", Change: &domain.ProposedChange{Edits: []domain.TextEdit{{Old: "a", New: "b"}}},
		}}},
		domain.EntryAdded{Entry: domain.ToolCalled{ID: "s3", Name: "lookup", Action: domain.ToolAction{
			Kind: domain.ToolMCP, MCP: &domain.MCPCall{Server: "docs", Tool: "lookup"},
		}}},
	)
	lineWith(t, plainView(chatModel), "Ran 1 command, edited 1 file, 1 call to docs")
	chatModel, _ = press(t, chatModel, command("tooluse"))
	assertContains(t, detailOf(t, chatModel, "s1"), "shell · running", "$ make test")
	assertContains(t, detailOf(t, chatModel, "s2"), "a.go", "- a", "+ b")
	assertContains(t, detailOf(t, chatModel, "s3"), "docs · lookup")
}

func TestEscapeLeavesAnAgentThatCannotBeInterrupted(t *testing.T) {
	chat := &fakeChat{cannotInterrupt: true}
	chatModel := apply(newTestModel(chat), domain.TurnStarted{Index: 1})
	if strings.Contains(plainView(chatModel), "esc interrupt") {
		t.Error("offers esc interrupt")
	}
	press(t, chatModel, escKey)
	if chat.interrupts != 0 {
		t.Errorf("interrupts %d", chat.interrupts)
	}
}

func TestPendingMessagesShowUntilTaken(t *testing.T) {
	chat := &fakeChat{}
	chatModel := typeText(t, newTestModel(chat), "also check the docs")
	chatModel, _ = press(t, chatModel, enterKey)
	chatModel = apply(chatModel,
		domain.TurnStarted{Index: 1},
		domain.MessagesPending{Messages: []domain.PendingMessage{
			{Text: "also check the docs", Sent: true},
			{Text: "and the tests", Comments: 2},
		}},
	)
	view := plainView(chatModel)
	for _, want := range []string{"┆ also check the docs · sent, not yet taken", "┆ 2 comments and the tests · queued"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}

	chatModel = apply(chatModel,
		domain.EntryAdded{Entry: domain.UserText{Text: "also check the docs"}},
		domain.MessagesPending{Messages: nil},
		domain.EntryAdded{Entry: domain.TurnRecorded{Turn: domain.Turn{Index: 1}}},
	)
	view = plainView(chatModel)
	if strings.Contains(view, "┆") || !strings.Contains(view, "┃ also check the docs") {
		t.Errorf("taken message still pending or missing:\n%s", view)
	}
	if chatModel.interruptible() {
		t.Error("still interruptible after the message was taken and the turn ended")
	}
}
