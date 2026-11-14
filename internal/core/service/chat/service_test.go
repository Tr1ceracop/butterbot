package chat

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

var testTime = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

type fakeWorkspace struct{}

func (fakeWorkspace) Workspace(context.Context) (domain.Workspace, error) {
	return domain.Workspace{Root: "/work", Repos: []domain.WorkspaceRepo{
		{Name: "api", Path: "/work/api"},
		{Name: "web", Path: "/work/web"},
	}}, nil
}

func (fakeWorkspace) MergeBase(_ context.Context, repo domain.WorkspaceRepo) (string, error) {
	return "base(" + repo.Path + ")", nil
}

type fakeAgent struct {
	events     chan domain.AgentEvent
	sent       chan string
	interrupts chan struct{}
	exitErr    error
	closeOnce  sync.Once
	mutex      sync.Mutex
	answers    map[string]domain.PermissionDecision
	closed     bool
	// exitsOnlyWhenKilled makes Close wait for Kill, like an agent with
	// background work.
	exitsOnlyWhenKilled bool
	killed              chan struct{}
	killOnce            sync.Once
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{
		events:     make(chan domain.AgentEvent),
		sent:       make(chan string, 8),
		interrupts: make(chan struct{}, 8),
		answers:    map[string]domain.PermissionDecision{},
		killed:     make(chan struct{}),
	}
}

func (agent *fakeAgent) Events() <-chan domain.AgentEvent { return agent.events }
func (agent *fakeAgent) Send(_ context.Context, text string) error {
	agent.sent <- text
	return nil
}
func (agent *fakeAgent) Interrupt(context.Context) error {
	agent.interrupts <- struct{}{}
	return nil
}
func (agent *fakeAgent) AnswerPermission(_ context.Context, requestID string, decision domain.PermissionDecision) error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.answers[requestID] = decision
	return nil
}
func (agent *fakeAgent) Close() error {
	if agent.exitsOnlyWhenKilled {
		<-agent.killed
	}
	agent.exit()
	return agent.exitErr
}

func (agent *fakeAgent) Kill() error {
	agent.killOnce.Do(func() { close(agent.killed) })
	agent.exit()
	return nil
}

func (agent *fakeAgent) wasKilled() bool {
	select {
	case <-agent.killed:
		return true
	default:
		return false
	}
}

func (agent *fakeAgent) exit() {
	agent.closeOnce.Do(func() {
		agent.mutex.Lock()
		agent.closed = true
		agent.mutex.Unlock()
		close(agent.events)
	})
}

type fakeLauncher struct {
	agent        *fakeAgent
	capabilities domain.AgentCapabilities
	launches     []domain.AgentLaunch
	roots        []string
}

func (launcher *fakeLauncher) Capabilities() domain.AgentCapabilities {
	return launcher.capabilities
}

func (launcher *fakeLauncher) Launch(_ context.Context, workspaceRoot string, launch domain.AgentLaunch) (port.AgentSession, error) {
	launcher.launches = append(launcher.launches, launch)
	launcher.roots = append(launcher.roots, workspaceRoot)
	return launcher.agent, nil
}

type fakeSnapshots struct {
	mutex   sync.Mutex
	counter int
	diffs   []string
	diffErr error
}

func (snapshots *fakeSnapshots) Take(_ context.Context, repo domain.WorkspaceRepo) (string, error) {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	snapshots.counter++
	return fmt.Sprintf("%s-%d", repo.Name, snapshots.counter), nil
}

func (snapshots *fakeSnapshots) Diff(_ context.Context, repo, from, to string) ([]domain.FileDiff, error) {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	if snapshots.diffErr != nil {
		return nil, snapshots.diffErr
	}
	snapshots.diffs = append(snapshots.diffs, from+".."+to)
	hunk := domain.Hunk{Lines: []domain.DiffLine{{Kind: domain.LineRemoved}, {Kind: domain.LineAdded}, {Kind: domain.LineAdded}}}
	return []domain.FileDiff{{Repo: repo, NewPath: from + ".." + to, Hunks: []domain.Hunk{hunk}}}, nil
}

type fakeConversations struct {
	mutex    sync.Mutex
	sessions []string
	logs     map[string][]domain.ChatEntry
	locked   map[string]bool
}

func newFakeConversations() *fakeConversations {
	return &fakeConversations{logs: map[string][]domain.ChatEntry{}, locked: map[string]bool{}}
}

func (store *fakeConversations) Sessions() ([]string, error) {
	return store.sessions, nil
}

func (store *fakeConversations) Lock(sessionID string) (func() error, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	if store.locked[sessionID] {
		return nil, domain.ErrSessionInUse
	}
	store.locked[sessionID] = true
	return func() error {
		store.mutex.Lock()
		defer store.mutex.Unlock()
		store.locked[sessionID] = false
		return nil
	}, nil
}

func (store *fakeConversations) Load(sessionID string) ([]domain.ChatEntry, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return slices.Clone(store.logs[sessionID]), nil
}

func (store *fakeConversations) Append(sessionID string, entry domain.ChatEntry) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	store.logs[sessionID] = append(store.logs[sessionID], entry)
	return nil
}

func (store *fakeConversations) isLocked(sessionID string) bool {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return store.locked[sessionID]
}

func (store *fakeConversations) log(sessionID string) []domain.ChatEntry {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return slices.Clone(store.logs[sessionID])
}

type fakeRenderer struct {
	mutex     sync.Mutex
	ranges    []domain.DiffRange
	unchanged map[string]bool
}

func (renderer *fakeRenderer) RenderRange(_ context.Context, diffRange domain.DiffRange) (domain.RenderedDiff, error) {
	renderer.mutex.Lock()
	defer renderer.mutex.Unlock()
	renderer.ranges = append(renderer.ranges, diffRange)
	if renderer.unchanged[diffRange.Repo] {
		return domain.RenderedDiff{}, nil
	}
	file := domain.FileDiff{Repo: diffRange.Repo, NewPath: diffRange.From + ".." + diffRange.To}
	return domain.RenderedDiff{Files: []domain.FileDiff{file}, Coloring: domain.DiffColoredByGit}, nil
}

func (renderer *fakeRenderer) RenderChange(_ context.Context, change domain.FileChange) (domain.RenderedDiff, error) {
	return domain.RenderedDiff{Files: []domain.FileDiff{{NewPath: change.Path}}}, nil
}

func (renderer *fakeRenderer) HostView(_ context.Context, diffRange domain.DiffRange, sideBySide bool) (domain.HostCommand, error) {
	argv := []string{"git", "diff", diffRange.From, diffRange.To, "--", diffRange.Path}
	if sideBySide {
		argv = append(argv, "side-by-side")
	}
	return domain.HostCommand{Argv: argv, Dir: diffRange.Repo}, nil
}

func (renderer *fakeRenderer) takeRanges() []domain.DiffRange {
	renderer.mutex.Lock()
	defer renderer.mutex.Unlock()
	ranges := renderer.ranges
	renderer.ranges = nil
	return ranges
}

type fixture struct {
	service       *Service
	renderer      *fakeRenderer
	agent         *fakeAgent
	launcher      *fakeLauncher
	snapshots     *fakeSnapshots
	conversations *fakeConversations
}

func newFixture() fixture {
	agent := newFakeAgent()
	launcher := &fakeLauncher{agent: agent, capabilities: domain.AgentCapabilities{Resume: true, PermissionPrompts: true, Interrupt: true}}
	snapshots := &fakeSnapshots{}
	conversations := newFakeConversations()
	renderer := &fakeRenderer{unchanged: map[string]bool{}}
	return fixture{
		renderer: renderer,
		service: New(Dependencies{
			Workspace:     fakeWorkspace{},
			Launcher:      launcher,
			Snapshots:     snapshots,
			Conversations: conversations,
			DiffRenderer:  renderer,
			Now:           func() time.Time { return testTime },
		}),
		agent:         agent,
		launcher:      launcher,
		snapshots:     snapshots,
		conversations: conversations,
	}
}

func nextUpdate(t *testing.T, chat port.ChatSession) domain.ChatUpdate {
	t.Helper()
	select {
	case update, open := <-chat.Updates():
		if !open {
			t.Fatal("updates closed")
		}
		return update
	case <-time.After(5 * time.Second):
		t.Fatal("no update")
	}
	return nil
}

func expectUpdates(t *testing.T, chat port.ChatSession, want ...domain.ChatUpdate) {
	t.Helper()
	for _, expected := range want {
		if got := nextUpdate(t, chat); !reflect.DeepEqual(got, expected) {
			t.Fatalf("update\n got %#v\nwant %#v", got, expected)
		}
	}
}

func expectSent(t *testing.T, agent *fakeAgent, want string) {
	t.Helper()
	select {
	case text := <-agent.sent:
		if text != want {
			t.Fatalf("sent %q, want %q", text, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%q not sent", want)
	}
}

func expectNothingSent(t *testing.T, agent *fakeAgent) {
	t.Helper()
	select {
	case text := <-agent.sent:
		t.Fatalf("unexpectedly sent %q", text)
	case <-time.After(50 * time.Millisecond):
	}
}

func expectInterrupt(t *testing.T, agent *fakeAgent) {
	t.Helper()
	select {
	case <-agent.interrupts:
	case <-time.After(5 * time.Second):
		t.Fatal("no interrupt")
	}
}

func closeChat(t *testing.T, chat port.ChatSession) error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- chat.Close() }()
	select {
	case err := <-result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("close hangs")
	}
	return nil
}

func TestNewSessionLogsOnceTheAgentNamesIt(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{Yolo: true, AgentArgs: []string{"--model", "haiku"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.AgentLaunch{{SkipPermissions: true, SystemPrompt: domain.ReviewPrompt, ExtraArgs: []string{"--model", "haiku"}}}; !reflect.DeepEqual(fixture.launcher.launches, want) {
		t.Errorf("launches %+v", fixture.launcher.launches)
	}
	if !slices.Equal(fixture.launcher.roots, []string{"/work"}) {
		t.Errorf("launched in %v", fixture.launcher.roots)
	}
	if len(chat.History()) != 0 {
		t.Errorf("history %v", chat.History())
	}

	if err := chat.Send(ctx, "hi"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "hi")
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "hi", At: testTime}}, domain.TurnStarted{Index: 1})

	fixture.agent.events <- domain.SessionStarted{SessionID: "s1", Model: "haiku"}
	expectUpdates(t, chat, domain.SessionBound{SessionID: "s1", Model: "haiku"})
	if !fixture.conversations.isLocked("s1") {
		t.Error("new session not locked")
	}
	fixture.agent.events <- domain.TextDelta{Text: "he"}
	fixture.agent.events <- domain.AgentText{Text: "hello"}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded, CostUSD: 0.5}
	turn := domain.Turn{
		Index: 1, Status: domain.TurnSucceeded, CostUSD: 0.5,
		Before: domain.SnapshotSet{"api": "api-1", "web": "web-2"},
		After:  domain.SnapshotSet{"api": "api-3", "web": "web-4"},
		Stats:  &domain.TurnStats{FilesChanged: 2, LinesAdded: 4, LinesRemoved: 2},
	}
	expectUpdates(t, chat,
		domain.ReplyStreamed{Text: "he"},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "hello"}},
		domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn}},
	)

	want := []domain.ChatEntry{
		domain.UserText{Text: "hi", At: testTime},
		domain.AgentReply{Text: "hello"},
		domain.TurnRecorded{Turn: turn},
	}
	if got := fixture.conversations.log("s1"); !reflect.DeepEqual(got, want) {
		t.Errorf("log\n got %#v\nwant %#v", got, want)
	}
	if turns := chat.Turns(); !reflect.DeepEqual(turns, []domain.Turn{turn}) {
		t.Errorf("turns %+v", turns)
	}

	files, err := chat.Diff(ctx, port.DiffScope{Turn: 1})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-1..api-3" || files[1].NewPath != "web-2..web-4" {
		t.Errorf("turn diff %+v, %v", files, err)
	}
	files, err = chat.Diff(ctx, port.DiffScope{})
	if err != nil || len(files) != 2 || files[0].NewPath != "base(/work/api)..api-5" {
		t.Errorf("diff since branching %+v, %v", files, err)
	}
	if _, err := chat.Diff(ctx, port.DiffScope{Turn: 9}); !errors.Is(err, domain.ErrNoSuchTurn) {
		t.Errorf("unknown turn: %v", err)
	}

	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
	if fixture.conversations.isLocked("s1") {
		t.Error("session still locked after close")
	}
}

func TestResumesNewestFreeSession(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s2", "s1"}
	fixture.conversations.locked["s2"] = true
	fixture.conversations.logs["s1"] = []domain.ChatEntry{
		domain.UserText{Text: "earlier"},
		domain.TurnRecorded{Turn: domain.Turn{Index: 3}},
	}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "s1" || !fixture.conversations.isLocked("s1") {
		t.Errorf("launch %+v, s1 locked %v", fixture.launcher.launches[0], fixture.conversations.isLocked("s1"))
	}
	if len(chat.History()) != 2 || len(chat.Turns()) != 1 {
		t.Errorf("history %v, turns %v", chat.History(), chat.Turns())
	}

	if err := chat.Send(ctx, "again"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "again")
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "again", At: testTime}}, domain.TurnStarted{Index: 4})
	if got := fixture.conversations.log("s1"); len(got) != 3 {
		t.Errorf("resumed session logs directly, got %d entries", len(got))
	}
	fixture.agent.events <- domain.SessionStarted{SessionID: "s1"}
	expectUpdates(t, chat, domain.SessionBound{SessionID: "s1"})
	fixture.agent.events <- domain.TurnEnded{}
	nextUpdate(t, chat)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestNewIgnoresStoredSessions(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s1"}
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{New: true})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "" || fixture.conversations.isLocked("s1") {
		t.Errorf("launch %+v", fixture.launcher.launches[0])
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestAgentWithoutResumeStartsFresh(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.Resume = false
	fixture.conversations.sessions = []string{"s1"}
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "" || fixture.conversations.isLocked("s1") || len(chat.History()) != 0 {
		t.Errorf("launch %+v, history %v", fixture.launcher.launches[0], chat.History())
	}
	if chat.Capabilities().Resume || !chat.Capabilities().Interrupt {
		t.Errorf("capabilities %+v", chat.Capabilities())
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestAgentWithoutInterruptOnlyDropsTheQueue(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.Interrupt = false
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "first")
	if err := chat.Send(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if err := chat.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fixture.agent.interrupts:
		t.Fatal("interrupted an agent that cannot be")
	case <-time.After(50 * time.Millisecond):
	}
	fixture.agent.events <- domain.TurnEnded{}
	expectNothingSent(t, fixture.agent)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMessagesQueueUntilTheTurnEnds(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first", "second"} {
		if err := chat.Send(ctx, text); err != nil {
			t.Fatal(err)
		}
	}
	expectSent(t, fixture.agent, "first")
	expectNothingSent(t, fixture.agent)

	fixture.agent.events <- domain.TurnEnded{}
	expectSent(t, fixture.agent, "second")

	if err := chat.Send(ctx, "third"); err != nil {
		t.Fatal(err)
	}
	if err := chat.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	expectInterrupt(t, fixture.agent)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnFailed}
	expectNothingSent(t, fixture.agent)

	if err := chat.Send(ctx, " "); err == nil {
		t.Error("empty message accepted")
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestPermissionAnswersAreLogged(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	request := domain.PermissionRequested{RequestID: "p1", ToolUseID: "t1", Tool: "Bash", Input: map[string]any{"command": "ls"}}
	fixture.agent.events <- request
	expectUpdates(t, chat, domain.PermissionAsked{Request: request})

	if err := chat.AnswerPermission(ctx, "p1", domain.PermissionDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.PermissionAnswered{ToolUseID: "t1", Tool: "Bash", Allowed: true}})
	fixture.agent.mutex.Lock()
	answer := fixture.agent.answers["p1"]
	fixture.agent.mutex.Unlock()
	if !answer.Allow {
		t.Errorf("agent got %+v", answer)
	}
	if err := chat.AnswerPermission(ctx, "p1", domain.PermissionDecision{}); err == nil {
		t.Error("answered twice")
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestCloseLetsTheInterruptedTurnFinish(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	fixture.agent.events <- domain.SessionStarted{SessionID: "s1"}

	closed := make(chan error, 1)
	go func() { closed <- chat.Close() }()
	expectInterrupt(t, fixture.agent)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnFailed}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close hangs")
	}
	log := fixture.conversations.log("s1")
	if recorded, ok := log[len(log)-1].(domain.TurnRecorded); !ok || recorded.Turn.Status != domain.TurnFailed || len(recorded.Turn.After) != 2 {
		t.Errorf("interrupted turn not recorded: %#v", log)
	}
	if fixture.conversations.isLocked("s1") {
		t.Error("session still locked")
	}
}

func TestAgentExitMidTurn(t *testing.T) {
	fixture := newFixture()
	fixture.agent.exitErr = errors.New("crashed")
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	_ = fixture.agent.Close()

	var stopped domain.AgentStopped
	var recorded domain.TurnRecorded
	for update := range chat.Updates() {
		switch update := update.(type) {
		case domain.EntryAdded:
			if entry, ok := update.Entry.(domain.TurnRecorded); ok {
				recorded = entry
			}
		case domain.AgentStopped:
			stopped = update
		}
	}
	if recorded.Turn.Status != domain.TurnFailed || recorded.Turn.Index != 1 {
		t.Errorf("turn %+v", recorded.Turn)
	}
	if stopped.Err == nil || stopped.Err.Error() != "crashed" {
		t.Errorf("stopped %+v", stopped)
	}
	if err := chat.Close(); err == nil {
		t.Error("close hides the exit error")
	}
}

func TestReviewIsSentRenderedAndLoggedStructured(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	file := domain.FileDiff{Repo: "api", NewPath: "x.go", Hunks: []domain.Hunk{
		{NewStart: 1, NewLines: 1, Lines: []domain.DiffLine{{Kind: domain.LineAdded, NewNo: 1, Text: "x := 1"}}},
	}}
	comment, err := domain.NewReviewComment(file, 1, "api-3", 0, 0, "Explain this.")
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.SendReview(ctx, nil, " "); err == nil {
		t.Error("empty review accepted")
	}
	if err := chat.SendReview(ctx, []domain.ReviewComment{comment}, "thanks"); err != nil {
		t.Fatal(err)
	}

	comment.ID = "c1-1"
	expectSent(t, fixture.agent, domain.RenderForAgent([]domain.ReviewComment{comment}, "thanks"))
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}, Text: "thanks", At: testTime}},
		domain.TurnStarted{Index: 1},
	)
	fixture.agent.events <- domain.TurnEnded{}
	nextUpdate(t, chat)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestCloseGivesUpOnATurnThatDoesNotEnd(t *testing.T) {
	fixture := newFixture()
	fixture.service.dependencies.CloseGrace = 20 * time.Millisecond
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "stuck"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "stuck")
	fixture.agent.events <- domain.SessionStarted{SessionID: "s1"}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
	log := fixture.conversations.log("s1")
	if recorded, ok := log[len(log)-1].(domain.TurnRecorded); !ok || recorded.Turn.Status != domain.TurnFailed {
		t.Errorf("stuck turn not recorded as failed: %#v", log)
	}
}

func TestToolCallsAreTimed(t *testing.T) {
	fixture := newFixture()
	var clockMutex sync.Mutex
	ticks := 0
	fixture.service.dependencies.Now = func() time.Time {
		clockMutex.Lock()
		defer clockMutex.Unlock()
		ticks++
		return testTime.Add(time.Duration(ticks) * time.Second)
	}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime.Add(time.Second)}}, domain.TurnStarted{Index: 1})

	listAction := domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "ls"}}
	fixture.agent.events <- domain.ToolUse{ID: "t1", Name: "Bash", Input: map[string]any{"command": "ls"}, Action: listAction}
	fixture.agent.events <- domain.ToolResult{ToolUseID: "t1", Kind: domain.ToolCommand, Text: "a", Command: &domain.CommandOutput{Stdout: "a"}}
	fixture.agent.events <- domain.ToolResult{ToolUseID: "unknown", Text: "b"}
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.ToolCalled{ID: "t1", Name: "Bash", Input: map[string]any{"command": "ls"}, Action: listAction, At: testTime.Add(2 * time.Second)}},
		domain.EntryAdded{Entry: domain.ToolFinished{
			ToolUseID: "t1", Output: "a", Command: &domain.CommandOutput{Stdout: "a"},
			Started: testTime.Add(2 * time.Second), Finished: testTime.Add(3 * time.Second),
		}},
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "unknown", Output: "b", Finished: testTime.Add(4 * time.Second)}},
	)
	fixture.agent.events <- domain.TurnEnded{}
	nextUpdate(t, chat)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestFailedTurnDiffOnlyWarns(t *testing.T) {
	fixture := newFixture()
	fixture.snapshots.diffErr = errors.New("git broke")
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime}}, domain.TurnStarted{Index: 1})
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	expectUpdates(t, chat, domain.ChatWarning{Text: "turn 1 stats: git broke"})
	added, ok := nextUpdate(t, chat).(domain.EntryAdded)
	if recorded, isTurn := added.Entry.(domain.TurnRecorded); !ok || !isTurn || recorded.Turn.Status != domain.TurnSucceeded || recorded.Turn.Stats != nil {
		t.Errorf("turn %#v", added)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestRenderedDiffsFollowTheScope(t *testing.T) {
	fixture := newFixture()
	fixture.renderer.unchanged["web"] = true
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	for {
		if added, ok := nextUpdate(t, chat).(domain.EntryAdded); ok {
			if _, recorded := added.Entry.(domain.TurnRecorded); recorded {
				break
			}
		}
	}

	rendered, err := chat.RenderDiff(ctx, port.DiffScope{Turn: 1}, port.DiffTarget{})
	if err != nil || len(rendered) != 1 || rendered[0].Files[0].NewPath != "api-1..api-3" {
		t.Errorf("turn diff %+v, %v", rendered, err)
	}
	wantRanges := []domain.DiffRange{{Repo: "api", From: "api-1", To: "api-3"}, {Repo: "web", From: "web-2", To: "web-4"}}
	if got := fixture.renderer.takeRanges(); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("turn ranges %+v", got)
	}

	rendered, err = chat.RenderDiff(ctx, port.DiffScope{}, port.DiffTarget{Repo: "api", Path: "main.go"})
	if err != nil || len(rendered) != 1 {
		t.Errorf("branch diff %+v, %v", rendered, err)
	}
	wantRanges = []domain.DiffRange{{Repo: "api", From: "base(/work/api)", To: "api-5", Path: "main.go"}}
	if got := fixture.renderer.takeRanges(); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("branch ranges %+v", got)
	}

	if _, err := chat.RenderDiff(ctx, port.DiffScope{Turn: 9}, port.DiffTarget{}); !errors.Is(err, domain.ErrNoSuchTurn) {
		t.Errorf("unknown turn: %v", err)
	}
	if _, err := chat.RenderDiff(ctx, port.DiffScope{Turn: 1}, port.DiffTarget{Path: "main.go"}); err == nil {
		t.Error("a path without a repo is accepted")
	}

	command, err := chat.HostDiffView(ctx, port.DiffScope{Turn: 1}, port.DiffTarget{Repo: "web", Path: "app.ts"}, true)
	if want := []string{"git", "diff", "web-2", "web-4", "--", "app.ts", "side-by-side"}; err != nil || !slices.Equal(command.Argv, want) || command.Dir != "web" {
		t.Errorf("host view %+v, %v", command, err)
	}
	if _, err := chat.HostDiffView(ctx, port.DiffScope{Turn: 1}, port.DiffTarget{}, false); err == nil {
		t.Error("a host view without a repo is accepted")
	}
	if _, err := chat.HostDiffView(ctx, port.DiffScope{Turn: 1}, port.DiffTarget{Repo: "docs"}, false); err == nil {
		t.Error("a host view of an unknown repo is accepted")
	}

	preview, err := chat.RenderChange(ctx, domain.FileChange{Path: "a.go", After: "x\n", Created: true})
	if err != nil || preview.Files[0].NewPath != "a.go" {
		t.Errorf("preview %+v, %v", preview, err)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestKillStopsTheAgentAtOnceAndRecordsTheTurnAsStopped(t *testing.T) {
	fixture := newFixture()
	fixture.agent.exitsOnlyWhenKilled = true
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	fixture.agent.events <- domain.SessionStarted{SessionID: "s1"}

	result := make(chan error, 1)
	go func() { result <- chat.Kill() }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("kill waits")
	}
	if !fixture.agent.wasKilled() {
		t.Error("agent not killed")
	}
	select {
	case <-fixture.agent.interrupts:
		t.Error("kill interrupted the agent first")
	default:
	}
	log := fixture.conversations.log("s1")
	recorded, ok := log[len(log)-1].(domain.TurnRecorded)
	if !ok || recorded.Turn.Status != domain.TurnFailed || recorded.Turn.Index != 1 || len(recorded.Turn.After) != 2 {
		t.Errorf("killed turn not recorded as stopped: %#v", log)
	}
	if fixture.conversations.isLocked("s1") {
		t.Error("session still locked")
	}
}

func TestCloseKillsAnIdleAgentThatDoesNotExit(t *testing.T) {
	fixture := newFixture()
	fixture.agent.exitsOnlyWhenKilled = true
	fixture.service.dependencies.ExitGrace = 20 * time.Millisecond
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
	if !fixture.agent.wasKilled() {
		t.Error("agent not killed")
	}
}

func TestCloseLeavesAnIdleAgentThatExits(t *testing.T) {
	fixture := newFixture()
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
	if fixture.agent.wasKilled() {
		t.Error("agent killed though it exited")
	}
}
