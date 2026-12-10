package chat

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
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

// WorktreeBase knows the worktrees below .claude/worktrees only.
func (fakeWorkspace) WorktreeBase(_ context.Context, repo, worktree domain.WorkspaceRepo) (string, error) {
	if !strings.HasPrefix(worktree.Path, repo.Path+"/.claude/worktrees/") {
		return "", domain.ErrNoWorktree
	}
	return "fork(" + worktree.Path + ")", nil
}

type fakeAgent struct {
	events     chan domain.AgentEvent
	sent       chan string
	interrupts chan struct{}
	exitErr    error
	sendErr    error
	closeOnce  sync.Once
	mutex      sync.Mutex
	answers    map[string]domain.PermissionDecision
	closed     bool
	// exitsOnlyWhenKilled makes Close wait for Kill, like an agent with
	// background work.
	exitsOnlyWhenKilled bool
	killed              chan struct{}
	killOnce            sync.Once
	models              []domain.AgentModel
	modelsSet           []string
	setModelErr         error
	mcpServers          []domain.MCPServer
	reconnectErrs       map[string]error
	reconnected         []string
	redirects           []string
	reviewAnswers       map[string]domain.ReviewToolAnswer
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
	if agent.sendErr != nil {
		return agent.sendErr
	}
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
func (agent *fakeAgent) AnswerReviewTool(_ context.Context, callID string, answer domain.ReviewToolAnswer) error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	if agent.reviewAnswers == nil {
		agent.reviewAnswers = map[string]domain.ReviewToolAnswer{}
	}
	agent.reviewAnswers[callID] = answer
	return nil
}
func (agent *fakeAgent) Models(context.Context) ([]domain.AgentModel, error) {
	return agent.models, nil
}
func (agent *fakeAgent) MCPServers(context.Context) ([]domain.MCPServer, error) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return slices.Clone(agent.mcpServers), nil
}
func (agent *fakeAgent) ReconnectMCPServer(_ context.Context, name string) error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	if err := agent.reconnectErrs[name]; err != nil {
		return err
	}
	agent.reconnected = append(agent.reconnected, name)
	for index := range agent.mcpServers {
		if agent.mcpServers[index].Name == name {
			agent.mcpServers[index].Status = domain.MCPConnected
		}
	}
	return nil
}
func (agent *fakeAgent) SignInMCPServer(_ context.Context, name string) (domain.MCPSignIn, error) {
	return domain.MCPSignIn{URL: "https://auth.example/" + name, AwaitsRedirect: true}, nil
}
func (agent *fakeAgent) FinishMCPSignIn(_ context.Context, name, redirectURL string) error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.redirects = append(agent.redirects, name+" "+redirectURL)
	return nil
}
func (agent *fakeAgent) SetModel(_ context.Context, model string) (string, error) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	if agent.setModelErr != nil {
		return "", agent.setModelErr
	}
	agent.modelsSet = append(agent.modelsSet, model)
	return "resolved-" + model, nil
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
	// noChanges makes every diff empty, as for equal worktrees.
	noChanges bool
	kept      []string
	combined  [][]domain.DiffRange
	// conflict makes Combine fail as for steps changing the same lines.
	conflict bool
}

func (snapshots *fakeSnapshots) keptSnapshots() []string {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	return slices.Clone(snapshots.kept)
}

func (snapshots *fakeSnapshots) combinedSteps() [][]domain.DiffRange {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	return slices.Clone(snapshots.combined)
}

func (snapshots *fakeSnapshots) setConflict(conflict bool) {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	snapshots.conflict = conflict
}

func (snapshots *fakeSnapshots) Peek(ctx context.Context, repo domain.WorkspaceRepo) (string, error) {
	commit, err := snapshots.Take(ctx, repo)
	return "peek-" + commit, err
}

func (snapshots *fakeSnapshots) Keep(_ context.Context, repo, commit string) error {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	snapshots.kept = append(snapshots.kept, repo+":"+commit)
	return nil
}

func (snapshots *fakeSnapshots) Combine(_ context.Context, repo, base string, steps []domain.DiffRange) (string, error) {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	if snapshots.conflict {
		return "", &domain.StepsConflictError{Repo: repo, Paths: []string{"main.go"}}
	}
	snapshots.combined = append(snapshots.combined, steps)
	return fmt.Sprintf("combined-%s-%d", repo, len(steps)), nil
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
	if snapshots.noChanges {
		return nil, nil
	}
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

func (store *fakeConversations) Sessions() ([]domain.SessionSummary, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	var sessions []domain.SessionSummary
	for _, sessionID := range store.sessions {
		summary := domain.SessionSummary{ID: sessionID, InUse: store.locked[sessionID]}
		for _, entry := range store.logs[sessionID] {
			if origin, ok := entry.(domain.SessionOrigin); ok {
				summary.AgentDir = origin.AgentDir
			}
		}
		sessions = append(sessions, summary)
	}
	return sessions, nil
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

// nextUpdate skips MessagesPending, which nextPending reads.
func nextUpdate(t *testing.T, chat port.ChatSession) domain.ChatUpdate {
	t.Helper()
	for {
		update := nextAnyUpdate(t, chat)
		if _, pending := update.(domain.MessagesPending); !pending {
			return update
		}
	}
}

func nextAnyUpdate(t *testing.T, chat port.ChatSession) domain.ChatUpdate {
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

// nextPending skips other updates up to the next MessagesPending.
func nextPending(t *testing.T, chat port.ChatSession) []domain.PendingMessage {
	t.Helper()
	for {
		if pending, ok := nextAnyUpdate(t, chat).(domain.MessagesPending); ok {
			return pending.Messages
		}
	}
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

func (snapshots *fakeSnapshots) setNoChanges(noChanges bool) {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	snapshots.noChanges = noChanges
}

// takeUp makes the agent begin a turn for the oldest sent message.
func takeUp(agent *fakeAgent) {
	agent.events <- domain.TurnBegan{}
	agent.events <- domain.MessageTaken{}
}

// updatesUntil collects updates up to and including the first that last accepts.
func updatesUntil(t *testing.T, chat port.ChatSession, last func(domain.ChatUpdate) bool) []domain.ChatUpdate {
	t.Helper()
	var updates []domain.ChatUpdate
	for {
		update := nextUpdate(t, chat)
		updates = append(updates, update)
		if last(update) {
			return updates
		}
	}
}

func isTurnRecorded(update domain.ChatUpdate) bool {
	added, ok := update.(domain.EntryAdded)
	if !ok {
		return false
	}
	_, recorded := added.Entry.(domain.TurnRecorded)
	return recorded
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
	if want := []domain.AgentLaunch{{SkipPermissions: true, SystemPrompt: domain.SystemPrompt, ExtraArgs: []string{"--model", "haiku"}}}; !reflect.DeepEqual(fixture.launcher.launches, want) {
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
	takeUp(fixture.agent)
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "hi", At: testTime}}, domain.TurnStarted{Index: 1})

	fixture.agent.events <- domain.SessionStarted{SessionID: "s1", Model: "haiku"}
	expectUpdates(t, chat, domain.SessionBound{SessionID: "s1", Model: "haiku"})
	if got := chat.SessionID(); got != "s1" {
		t.Errorf("session id %q after binding, want s1", got)
	}
	if !fixture.conversations.isLocked("s1") {
		t.Error("new session not locked")
	}
	fixture.agent.events <- domain.TextDelta{Text: "he"}
	fixture.agent.events <- domain.AgentText{Text: "hello"}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded, CostUSD: 0.5}
	turn := domain.Turn{
		Index: 1, Status: domain.TurnSucceeded, CostUSD: 0.5,
		Before: domain.SnapshotSet{"api": "api-1", "web": "web-2"},
		Stats:  &domain.TurnStats{FilesChanged: 2, LinesAdded: 4, LinesRemoved: 2},
	}
	expectUpdates(t, chat,
		domain.ReplyStreamed{Text: "he"},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "hello"}},
		domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn}},
	)

	want := []domain.ChatEntry{
		domain.SessionOrigin{AgentDir: "/work"},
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

	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 1})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-1..peek-api-7" || files[1].NewPath != "web-2..peek-web-8" {
		t.Errorf("latest turn diff %+v, %v; want it to end now", files, err)
	}
	if _, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 9}); !errors.Is(err, domain.ErrNoSuchTurn) {
		t.Errorf("unknown turn: %v", err)
	}

	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
	if fixture.conversations.isLocked("s1") {
		t.Error("session still locked after close")
	}
}

func TestResumesTheChosenSession(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s2", "s1"}
	fixture.conversations.logs["s1"] = []domain.ChatEntry{
		domain.UserText{Text: "earlier"},
		domain.TurnRecorded{Turn: domain.Turn{Index: 3}},
	}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{SessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "s1" || !fixture.conversations.isLocked("s1") || fixture.conversations.isLocked("s2") {
		t.Errorf("launch %+v, s1 locked %v", fixture.launcher.launches[0], fixture.conversations.isLocked("s1"))
	}
	if chat.SessionID() != "s1" {
		t.Errorf("session id %q, want s1 before the agent reports it", chat.SessionID())
	}
	if len(chat.History()) != 2 || len(chat.Turns()) != 1 {
		t.Errorf("history %v, turns %v", chat.History(), chat.Turns())
	}

	if err := chat.Send(ctx, "again"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "again")
	takeUp(fixture.agent)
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

func TestResumesBySessionIDPrefix(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"0c078ae2-2f24", "101b5f2c-a1c9"}
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{SessionID: "0c07"})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "0c078ae2-2f24" || chat.SessionID() != "0c078ae2-2f24" {
		t.Errorf("launch %+v, session id %q", fixture.launcher.launches[0], chat.SessionID())
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesSessionsItCannotResume(t *testing.T) {
	for name, test := range map[string]struct {
		sessionID string
		wantErr   error
	}{
		"unknown":   {"s9", domain.ErrNoSuchSession},
		"ambiguous": {"s", domain.ErrAmbiguousSession},
		"held":      {"s2", domain.ErrSessionInUse},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newFixture()
			fixture.conversations.sessions = []string{"s1", "s2"}
			fixture.conversations.locked["s2"] = true
			if _, err := fixture.service.Open(context.Background(), port.ChatOptions{SessionID: test.sessionID}); !errors.Is(err, test.wantErr) {
				t.Errorf("got %v, want %v", err, test.wantErr)
			}
			if len(fixture.launcher.launches) != 0 || fixture.conversations.isLocked("s1") {
				t.Errorf("launches %+v, s1 locked %v", fixture.launcher.launches, fixture.conversations.isLocked("s1"))
			}
		})
	}
}

func TestContinueResumesTheNewestFreeSession(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s3", "s2", "s1"}
	fixture.conversations.locked["s3"] = true
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "s2" || chat.SessionID() != "s2" || fixture.conversations.isLocked("s1") {
		t.Errorf("launch %+v, session id %q", fixture.launcher.launches[0], chat.SessionID())
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestContinueOnlyResumesSessionsStartedInTheAgentDir(t *testing.T) {
	fixture := newFixture()
	fixture.service.dependencies.AgentDir = "/work/api"
	fixture.conversations.sessions = []string{"in-root", "in-api", "in-web"}
	fixture.conversations.logs["in-api"] = []domain.ChatEntry{domain.SessionOrigin{AgentDir: "/work/api"}}
	fixture.conversations.logs["in-web"] = []domain.ChatEntry{domain.SessionOrigin{AgentDir: "/work/web"}}
	var warnings strings.Builder
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{Continue: true, Warnings: &warnings})
	if err != nil {
		t.Fatal(err)
	}
	if chat.SessionID() != "in-api" || !slices.Equal(fixture.launcher.roots, []string{"/work/api"}) {
		t.Errorf("session id %q, launched in %v", chat.SessionID(), fixture.launcher.roots)
	}
	if chat.Workspace().AgentDir != "/work/api" || chat.Workspace().Root != "/work" {
		t.Errorf("workspace %+v", chat.Workspace())
	}
	if warnings.Len() != 0 {
		t.Errorf("warnings %q", warnings.String())
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestResumingASessionFromAnotherDirWarns(t *testing.T) {
	fixture := newFixture()
	fixture.service.dependencies.AgentDir = "/work/api"
	fixture.conversations.sessions = []string{"legacy"}
	var warnings strings.Builder
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{SessionID: "legacy", Warnings: &warnings})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fixture.launcher.roots, []string{"/work/api"}) {
		t.Errorf("launched in %v, want the current agent dir", fixture.launcher.roots)
	}
	if !strings.Contains(warnings.String(), "began in /work;") {
		t.Errorf("warnings %q, want one naming the root an old log began in", warnings.String())
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestContinueNeedsAFreeSession(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s1"}
	fixture.conversations.locked["s1"] = true
	if _, err := fixture.service.Open(context.Background(), port.ChatOptions{Continue: true}); !errors.Is(err, domain.ErrNoSessionToResume) {
		t.Errorf("got %v, want %v", err, domain.ErrNoSessionToResume)
	}
	if len(fixture.launcher.launches) != 0 {
		t.Errorf("launched %+v", fixture.launcher.launches)
	}
	fixture.launcher.capabilities.Resume = false
	if _, err := fixture.service.Open(context.Background(), port.ChatOptions{Continue: true}); !errors.Is(err, domain.ErrCannotResume) {
		t.Errorf("without resume: got %v, want %v", err, domain.ErrCannotResume)
	}
}

func TestNewSessionByDefault(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s1"}
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.launcher.launches[0].ResumeSessionID != "" || fixture.conversations.isLocked("s1") || chat.SessionID() != "" {
		t.Errorf("launch %+v, session id %q", fixture.launcher.launches[0], chat.SessionID())
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestAgentWithoutResumeOnlyStartsFresh(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.Resume = false
	fixture.conversations.sessions = []string{"s1"}
	if _, err := fixture.service.Open(context.Background(), port.ChatOptions{SessionID: "s1"}); !errors.Is(err, domain.ErrCannotResume) {
		t.Errorf("resuming: got %v, want %v", err, domain.ErrCannotResume)
	}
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

func TestAgentWithoutInterruptKeepsTheQueue(t *testing.T) {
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
	takeUp(fixture.agent)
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
	expectSent(t, fixture.agent, "second")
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
	takeUp(fixture.agent)
	expectNothingSent(t, fixture.agent)

	fixture.agent.events <- domain.TurnEnded{}
	expectSent(t, fixture.agent, "second")
	takeUp(fixture.agent)

	if err := chat.Send(ctx, "third"); err != nil {
		t.Fatal(err)
	}
	if err := chat.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	expectInterrupt(t, fixture.agent)
	expectNothingSent(t, fixture.agent)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnFailed}
	expectSent(t, fixture.agent, "third")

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
	takeUp(fixture.agent)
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
	if recorded, ok := log[len(log)-1].(domain.TurnRecorded); !ok || recorded.Turn.Status != domain.TurnFailed || len(recorded.Turn.Before) != 2 {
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
	takeUp(fixture.agent)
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

	comment.ID = "c1"
	expectSent(t, fixture.agent, domain.RenderForAgent([]domain.ReviewComment{comment}, "thanks"))
	takeUp(fixture.agent)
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
	takeUp(fixture.agent)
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
	takeUp(fixture.agent)
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime.Add(time.Second)}}, domain.TurnStarted{Index: 1})

	listAction := domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "ls"}}
	fixture.agent.events <- domain.ToolUse{ID: "t1", Name: "Bash", Input: map[string]any{"command": "ls"}, Action: listAction}
	fixture.agent.events <- domain.ToolResult{ToolUseID: "t1", Kind: domain.ToolCommand, Text: "a", Command: &domain.CommandOutput{Stdout: "a"}}
	fixture.agent.events <- domain.ToolResult{ToolUseID: "unknown", Text: "b"}
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.ToolCalled{ID: "t1", Name: "Bash", Input: map[string]any{"command": "ls"}, Action: listAction, At: testTime.Add(2 * time.Second),
			Before: domain.SnapshotSet{"api": "api-1", "web": "web-2"}}},
		domain.EntryAdded{Entry: domain.ToolFinished{
			ToolUseID: "t1", Output: "a", Command: &domain.CommandOutput{Stdout: "a"},
			Started: testTime.Add(2 * time.Second), Finished: testTime.Add(3 * time.Second),
			After: domain.SnapshotSet{"api": "api-5", "web": "web-6"},
			Stats: &domain.TurnStats{FilesChanged: 2, LinesAdded: 4, LinesRemoved: 2},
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
	takeUp(fixture.agent)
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
	takeUp(fixture.agent)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	for {
		if added, ok := nextUpdate(t, chat).(domain.EntryAdded); ok {
			if _, recorded := added.Entry.(domain.TurnRecorded); recorded {
				break
			}
		}
	}

	turnScope := port.DiffScope{Kind: port.ScopeTurn, Turn: 1}
	rendered, err := chat.RenderDiff(ctx, turnScope, port.DiffTarget{})
	if err != nil || len(rendered) != 1 || rendered[0].Files[0].NewPath != "api-1..peek-api-7" {
		t.Errorf("turn diff %+v, %v", rendered, err)
	}
	wantRanges := []domain.DiffRange{{Repo: "api", From: "api-1", To: "peek-api-7"}, {Repo: "web", From: "web-2", To: "peek-web-8"}}
	if got := fixture.renderer.takeRanges(); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("turn ranges %+v", got)
	}

	rendered, err = chat.RenderDiff(ctx, turnScope, port.DiffTarget{Repo: "api", Path: "main.go"})
	if err != nil || len(rendered) != 1 {
		t.Errorf("one file's turn diff %+v, %v", rendered, err)
	}
	wantRanges = []domain.DiffRange{{Repo: "api", From: "api-1", To: "peek-api-9", Path: "main.go"}}
	if got := fixture.renderer.takeRanges(); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("one file's turn ranges %+v", got)
	}

	if _, err := chat.RenderDiff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 9}, port.DiffTarget{}); !errors.Is(err, domain.ErrNoSuchTurn) {
		t.Errorf("unknown turn: %v", err)
	}
	if _, err := chat.RenderDiff(ctx, turnScope, port.DiffTarget{Path: "main.go"}); err == nil {
		t.Error("a path without a repo is accepted")
	}

	command, err := chat.HostDiffView(ctx, turnScope, port.DiffTarget{Repo: "web", Path: "app.ts"}, true)
	if want := []string{"git", "diff", "web-2", "peek-web-10", "--", "app.ts", "side-by-side"}; err != nil || !slices.Equal(command.Argv, want) || command.Dir != "web" {
		t.Errorf("host view %+v, %v", command, err)
	}
	if _, err := chat.HostDiffView(ctx, turnScope, port.DiffTarget{}, false); err == nil {
		t.Error("a host view without a repo is accepted")
	}
	if _, err := chat.HostDiffView(ctx, turnScope, port.DiffTarget{Repo: "docs"}, false); err == nil {
		t.Error("a host view of an unknown repo is accepted")
	}

	if path, err := chat.FilePath(turnScope, port.DiffTarget{Repo: "web", Path: "src/app.ts"}); err != nil || path != "/work/web/src/app.ts" {
		t.Errorf("file path %q, %v", path, err)
	}
	for _, target := range []port.DiffTarget{{Repo: "web"}, {Path: "app.ts"}, {Repo: "docs", Path: "app.ts"}} {
		if _, err := chat.FilePath(turnScope, target); err == nil {
			t.Errorf("file path of %+v is accepted", target)
		}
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
	takeUp(fixture.agent)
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
	if !ok || recorded.Turn.Status != domain.TurnFailed || recorded.Turn.Index != 1 || len(recorded.Turn.Before) != 2 {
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

func TestAgentStartsATurnOfItsOwn(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.AgentText{Text: "the tests pass"}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	turn := domain.Turn{
		Index: 1, ByAgent: true, Status: domain.TurnSucceeded,
		Before: domain.SnapshotSet{"api": "api-1", "web": "web-2"},
		Stats:  &domain.TurnStats{FilesChanged: 2, LinesAdded: 4, LinesRemoved: 2},
	}
	expectUpdates(t, chat,
		domain.TurnStarted{Index: 1, ByAgent: true},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "the tests pass"}},
		domain.EntryAdded{Entry: domain.TurnRecorded{Turn: turn}},
	)
	if turns := chat.Turns(); !reflect.DeepEqual(turns, []domain.Turn{turn}) {
		t.Errorf("turns %+v", turns)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMessageSentAsTheAgentBeginsItsOwnTurnWaitsForTheNextTurn(t *testing.T) {
	fixture := newFixture()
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
	expectNothingSent(t, fixture.agent)

	fixture.agent.events <- domain.TurnBegan{}
	subagentCall := domain.ToolUse{ID: "sub1", Name: "Read", ParentToolUseID: "agent1", Action: domain.ToolAction{Kind: domain.ToolRead}}
	fixture.agent.events <- subagentCall
	fixture.agent.events <- domain.TaskChanged{Task: domain.Task{ID: "task1", ToolUseID: "agent1", Kind: domain.TaskSubagent, Status: domain.TaskCompleted}}
	fixture.agent.events <- domain.TextDelta{Text: "the subagent is done"}
	updates := updatesUntil(t, chat, func(update domain.ChatUpdate) bool { _, streamed := update.(domain.ReplyStreamed); return streamed })
	started := slices.IndexFunc(updates, func(update domain.ChatUpdate) bool { _, ok := update.(domain.TurnStarted); return ok })
	if started != len(updates)-2 || !reflect.DeepEqual(updates[started], domain.TurnStarted{Index: 1, ByAgent: true}) {
		t.Errorf("subagent events decided the origin, or no agent turn started: %#v", updates)
	}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)
	expectNothingSent(t, fixture.agent)

	fixture.snapshots.setNoChanges(true)
	takeUp(fixture.agent)
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserText{Text: "first", At: testTime}},
		domain.TurnStarted{Index: 2},
	)
	expectNothingSent(t, fixture.agent)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	expectSent(t, fixture.agent, "second")

	turns := chat.Turns()
	if len(turns) != 2 || !turns[0].ByAgent || turns[1].ByAgent || turns[1].Before["api"] != "api-7" {
		t.Errorf("turns %+v", turns)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestTurnRunsToTheNextTurnsStart(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)
	if running := chat.RunningTurn(); running != 0 {
		t.Errorf("running turn %d between turns", running)
	}

	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.AgentText{Text: "on it"}
	updatesUntil(t, chat, func(update domain.ChatUpdate) bool { _, started := update.(domain.TurnStarted); return started })
	if running := chat.RunningTurn(); running != 2 {
		t.Errorf("running turn %d, want 2", running)
	}
	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 1})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-1..api-5" {
		t.Errorf("turn 1 diff %+v, %v; want it to end at turn 2's start", files, err)
	}
	fixture.renderer.takeRanges()
	for range 2 {
		if _, err := chat.RenderDiff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 1}, port.DiffTarget{}); err != nil {
			t.Fatal(err)
		}
	}
	if rendered := fixture.renderer.takeRanges(); len(rendered) != 2 {
		t.Errorf("rendered %v; want each range rendered once", rendered)
	}
	files, err = chat.Diff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 2})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-5..peek-api-7" {
		t.Errorf("running turn diff %+v, %v; want it to end now", files, err)
	}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestResumedSessionTurnRunsToTheNewTurn(t *testing.T) {
	fixture := newFixture()
	fixture.conversations.sessions = []string{"s1"}
	fixture.conversations.logs["s1"] = []domain.ChatEntry{
		domain.UserComments{Comments: []domain.ReviewComment{{ID: "c1"}, {ID: "c2"}}},
		domain.TurnRecorded{Turn: domain.Turn{Index: 3, Before: domain.SnapshotSet{"api": "api-old", "web": "web-old"}}},
	}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{SessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	comment := domain.ReviewComment{Repo: "api", Path: "x.go", Body: "why?", Snapshot: "peek-api-9"}
	if err := chat.SendReview(ctx, []domain.ReviewComment{comment}, ""); err != nil {
		t.Fatal(err)
	}
	comment.ID = "c3"
	expectSent(t, fixture.agent, domain.RenderForAgent([]domain.ReviewComment{comment}, ""))
	takeUp(fixture.agent)
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}, At: testTime}},
		domain.TurnStarted{Index: 4},
	)
	if kept := fixture.snapshots.keptSnapshots(); !reflect.DeepEqual(kept, []string{"api:peek-api-9"}) {
		t.Errorf("kept %v, want the commented snapshot", kept)
	}
	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 3})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-old..api-1" {
		t.Errorf("history turn diff %+v, %v", files, err)
	}
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestToolCallsThatMayChangeFilesAreSnapshotted(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.ToolUse{ID: "read1", Name: "Read", Action: domain.ToolAction{Kind: domain.ToolRead}}
	fixture.agent.events <- domain.ToolResult{ToolUseID: "read1"}
	fixture.agent.events <- domain.ToolUse{ID: "bash1", Name: "Bash", Action: domain.ToolAction{Kind: domain.ToolCommand}}
	var called domain.ToolCalled
	for _, update := range updatesUntil(t, chat, func(update domain.ChatUpdate) bool {
		added, ok := update.(domain.EntryAdded)
		called, ok = added.Entry.(domain.ToolCalled)
		return ok && called.ID == "bash1"
	}) {
		if added, ok := update.(domain.EntryAdded); ok {
			if read, ok := added.Entry.(domain.ToolCalled); ok && read.ID == "read1" && read.Before != nil {
				t.Errorf("read snapshotted: %+v", read)
			}
		}
	}
	if !reflect.DeepEqual(called.Before, domain.SnapshotSet{"api": "api-1", "web": "web-2"}) {
		t.Errorf("command before %v; want the turn's start, the newest snapshot", called.Before)
	}
	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: "bash1"})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-1..peek-api-3" {
		t.Errorf("running call diff %+v, %v; want it to end now", files, err)
	}

	fixture.agent.events <- domain.ToolResult{ToolUseID: "bash1"}
	var finished domain.ToolFinished
	updatesUntil(t, chat, func(update domain.ChatUpdate) bool {
		added, _ := update.(domain.EntryAdded)
		var ok bool
		finished, ok = added.Entry.(domain.ToolFinished)
		return ok && finished.ToolUseID == "bash1"
	})
	if !reflect.DeepEqual(finished.After, domain.SnapshotSet{"api": "api-5", "web": "web-6"}) {
		t.Errorf("command after %v", finished.After)
	}
	if finished.Stats == nil || *finished.Stats != (domain.TurnStats{FilesChanged: 2, LinesAdded: 4, LinesRemoved: 2}) {
		t.Errorf("command stats %+v", finished.Stats)
	}
	files, err = chat.Diff(ctx, port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: "bash1"})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-1..api-5" {
		t.Errorf("call diff %+v, %v", files, err)
	}
	if _, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: "read1"}); !errors.Is(err, domain.ErrNoSuchToolCall) {
		t.Errorf("read call diff: %v", err)
	}
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestAgentScopeCombinesTheAgentsOwnSteps(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent.events <- domain.TurnBegan{}
	call := func(toolUseID, parent string) {
		fixture.agent.events <- domain.ToolUse{ID: toolUseID, ParentToolUseID: parent, Action: domain.ToolAction{Kind: domain.ToolEdit}}
		fixture.agent.events <- domain.ToolResult{ToolUseID: toolUseID, ParentToolUseID: parent}
	}
	fixture.agent.events <- domain.ToolUse{ID: "agent1", Action: domain.ToolAction{Kind: domain.ToolSubagent}}
	call("edit1", "")
	call("sub1", "agent1")
	call("edit2", "")
	fixture.agent.events <- domain.ToolResult{ToolUseID: "agent1"}
	updatesUntil(t, chat, func(update domain.ChatUpdate) bool {
		added, _ := update.(domain.EntryAdded)
		finished, ok := added.Entry.(domain.ToolFinished)
		return ok && finished.ToolUseID == "agent1"
	})

	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeAgent})
	if err != nil || len(files) != 2 || files[0].NewPath != "api-1..combined-api-2" {
		t.Errorf("main agent diff %+v, %v", files, err)
	}
	want := [][]domain.DiffRange{
		{{Repo: "api", From: "api-1", To: "api-3"}, {Repo: "api", From: "api-5", To: "api-7"}},
		{{Repo: "web", From: "web-2", To: "web-4"}, {Repo: "web", From: "web-6", To: "web-8"}},
	}
	if combined := fixture.snapshots.combinedSteps(); !reflect.DeepEqual(combined, want) {
		t.Errorf("combined %v, want the main agent's own edits only", combined)
	}
	if _, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeAgent, Agent: "nobody"}); !errors.Is(err, domain.ErrNoAgentChanges) {
		t.Errorf("agent without steps: %v", err)
	}
	fixture.snapshots.setConflict(true)
	var conflict *domain.StepsConflictError
	if _, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeAgent, Agent: "agent1"}); !errors.As(err, &conflict) {
		t.Errorf("conflicting steps: %v", err)
	}
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestCloseInterruptsBackgroundTasksBetweenTurns(t *testing.T) {
	fixture := newFixture()
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent.events <- domain.TaskChanged{Task: domain.Task{ID: "task1", Kind: domain.TaskCommand, Status: domain.TaskRunning}}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
	expectInterrupt(t, fixture.agent)
}

func TestToolStartsOfRunningBackgroundTasksOutlastTheTurn(t *testing.T) {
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
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.ToolUse{ID: "agent1", Name: "Agent"}
	fixture.agent.events <- domain.TaskChanged{Task: domain.Task{ID: "task1", ToolUseID: "agent1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}}
	fixture.agent.events <- domain.ToolUse{ID: "sub1", Name: "Agent", ParentToolUseID: "agent1"}
	fixture.agent.events <- domain.ToolUse{ID: "nested1", Name: "Bash", ParentToolUseID: "sub1"}
	fixture.agent.events <- domain.ToolUse{ID: "own1", Name: "Bash"}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)

	for _, toolUseID := range []string{"agent1", "sub1", "nested1", "own1"} {
		fixture.agent.events <- domain.ToolResult{ToolUseID: toolUseID}
		finished := nextUpdate(t, chat).(domain.EntryAdded).Entry.(domain.ToolFinished)
		if kept := !finished.Started.IsZero(); kept != (toolUseID != "own1") {
			t.Errorf("%s started %v", toolUseID, finished.Started)
		}
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestTasksStillRunningWhenTheAgentExitsAreStopped(t *testing.T) {
	fixture := newFixture()
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	first := domain.Task{ID: "task1", RunID: "run1", Kind: domain.TaskSubagent, Status: domain.TaskRunning}
	second := domain.Task{ID: "task2", RunID: "run1", Kind: domain.TaskCommand, Status: domain.TaskRunning}
	resumed := first
	resumed.RunID = "run2"
	fixture.agent.events <- domain.TaskChanged{Task: first}
	fixture.agent.events <- domain.TaskChanged{Task: second}
	fixture.agent.events <- domain.TaskChanged{Task: resumed}
	updatesUntil(t, chat, func(update domain.ChatUpdate) bool {
		changed, ok := update.(domain.TasksChanged)
		return ok && len(changed.Running) == 2 && changed.Running[0].RunID == "run2"
	})
	_ = fixture.agent.Close()

	stoppedFirst, stoppedSecond := resumed, second
	stoppedFirst.Status, stoppedSecond.Status = domain.TaskStopped, domain.TaskStopped
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.TaskUpdated{Task: stoppedFirst, At: testTime}},
		domain.EntryAdded{Entry: domain.TaskUpdated{Task: stoppedSecond, At: testTime}},
		domain.TasksChanged{},
		domain.AgentStopped{},
	)
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPermissionRequestDoesNotDecideTheOrigin(t *testing.T) {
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
	request := domain.PermissionRequested{RequestID: "p1", ToolUseID: "sub1", Tool: "Bash"}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- request
	fixture.agent.events <- domain.MessageTaken{}
	expectUpdates(t, chat,
		domain.PermissionAsked{Request: request},
		domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime}},
		domain.TurnStarted{Index: 1},
	)
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMessageNotTakenAfterATurnEndsCountsAsNotDelivered(t *testing.T) {
	fixture := newFixture()
	fixture.service.dependencies.TakeGrace = 50 * time.Millisecond
	fixture.snapshots.noChanges = true
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runAgentTurn := func() {
		fixture.agent.events <- domain.TurnBegan{}
		fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
		updatesUntil(t, chat, isTurnRecorded)
	}
	for _, text := range []string{"first", "second"} {
		if err := chat.Send(ctx, text); err != nil {
			t.Fatal(err)
		}
	}
	expectSent(t, fixture.agent, "first")
	runAgentTurn()
	fixture.agent.events <- domain.TurnBegan{}
	time.Sleep(100 * time.Millisecond)
	fixture.agent.events <- domain.MessageTaken{}
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserText{Text: "first", At: testTime}},
		domain.TurnStarted{Index: 2},
	)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)
	expectSent(t, fixture.agent, "second")

	if err := chat.Send(ctx, "third"); err != nil {
		t.Fatal(err)
	}
	runAgentTurn()
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserText{Text: "second", At: testTime}},
		domain.ChatWarning{Text: "message not delivered to the agent"},
	)
	expectSent(t, fixture.agent, "third")
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestTakenMessageKeepsTheSnapshotFromItsSending(t *testing.T) {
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
	takeUp(fixture.agent)
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)
	if turns := chat.Turns(); turns[0].Before["api"] != "api-1" {
		t.Errorf("turn before %v; want the send-time snapshot api-1", turns[0].Before)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMessageTheAgentCannotGetIsLoggedAndWarned(t *testing.T) {
	fixture := newFixture()
	fixture.agent.sendErr = errors.New("broken pipe")
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	comment := domain.ReviewComment{Repo: "api", Path: "x.go", Body: "why?"}
	if err := chat.SendReview(ctx, []domain.ReviewComment{comment}, "hi"); err != nil {
		t.Fatal(err)
	}
	comment.ID = "c1"
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}, Text: "hi", At: testTime}},
		domain.ChatWarning{Text: "message not delivered to the agent: broken pipe"},
	)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMessageUntakenWhenTheAgentStopsIsLoggedAndWarned(t *testing.T) {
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
	_ = fixture.agent.Close()
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime}},
		domain.ChatWarning{Text: "the agent stopped before taking the message"},
		domain.AgentStopped{},
	)
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTurnOfUnknownOriginRecordedWithAnUntakenMessage(t *testing.T) {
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
	fixture.agent.events <- domain.TurnBegan{}
	_ = fixture.agent.Close()
	updates := updatesUntil(t, chat, isTurnRecorded)
	want := []domain.ChatUpdate{
		domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime}},
		domain.ChatWarning{Text: "the agent stopped before taking the message"},
		domain.TurnStarted{Index: 1, ByAgent: true},
	}
	if len(updates) != 4 || !reflect.DeepEqual(updates[:3], want) {
		t.Errorf("updates %#v", updates)
	}
	expectUpdates(t, chat, domain.AgentStopped{})
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
}

type fakeFiles map[string]string

func (files fakeFiles) ReadFile(_ context.Context, path string) ([]byte, error) {
	content, known := files[path]
	if !known {
		return nil, errors.New("no such file")
	}
	return []byte(content), nil
}

func TestEditsWithoutPatchAreLocatedInTheFile(t *testing.T) {
	fixture := newFixture()
	fixture.service.dependencies.Files = fakeFiles{"/work/api/notes.txt": "alpha\nBETA\n", "/outside/notes.txt": "BETA\n"}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "work")
	takeUp(fixture.agent)
	expectUpdates(t, chat, domain.EntryAdded{Entry: domain.UserText{Text: "work", At: testTime}}, domain.TurnStarted{Index: 1})

	editAction := func(path, newText string) domain.ToolAction {
		return domain.ToolAction{Kind: domain.ToolEdit, Path: path, Change: &domain.ProposedChange{Edits: []domain.TextEdit{{Old: "beta", New: newText}}}}
	}
	calls := []struct {
		id     string
		action domain.ToolAction
		result domain.ToolResult
	}{
		{"located", editAction("/work/api/notes.txt", "BETA"), domain.ToolResult{}},
		{"missing", editAction("/work/api/notes.txt", "DELTA"), domain.ToolResult{}},
		{"outside", editAction("/outside/notes.txt", "BETA"), domain.ToolResult{}},
		{"failed", editAction("/work/api/notes.txt", "BETA"), domain.ToolResult{IsError: true}},
		{"written", domain.ToolAction{Kind: domain.ToolWrite, Path: "/work/api/new.txt", Change: &domain.ProposedChange{Content: "one\n"}}, domain.ToolResult{}},
	}
	edits := map[string]*domain.FileEdit{}
	for _, call := range calls {
		fixture.agent.events <- domain.ToolUse{ID: call.id, Name: "Edit", Action: call.action, ParentToolUseID: "agent"}
		result := call.result
		result.ToolUseID, result.ParentToolUseID = call.id, "agent"
		fixture.agent.events <- result
		nextUpdate(t, chat)
		finished := nextUpdate(t, chat).(domain.EntryAdded).Entry.(domain.ToolFinished)
		edits[call.id] = finished.Edit
	}
	if located := edits["located"]; located == nil || len(located.Hunks) != 1 || located.Hunks[0].Lines[1].Text != "beta" {
		t.Errorf("located %+v", located)
	}
	for _, id := range []string{"missing", "outside", "failed"} {
		if edits[id] != nil {
			t.Errorf("%s located as %+v", id, edits[id])
		}
	}
	if written := edits["written"]; written == nil || !written.Created || written.Hunks[0].Lines[0].Text != "one" {
		t.Errorf("written %+v", written)
	}
	fixture.agent.events <- domain.TurnEnded{}
	nextUpdate(t, chat)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func newMidTurnFixture() fixture {
	fixture := newFixture()
	fixture.launcher.capabilities.MidTurnMessages = true
	return fixture
}

func entriesOf(updates []domain.ChatUpdate) []domain.ChatEntry {
	var entries []domain.ChatEntry
	for _, update := range updates {
		if added, ok := update.(domain.EntryAdded); ok {
			entries = append(entries, added.Entry)
		}
	}
	return entries
}

func TestMessageSentDuringATurnJoinsIt(t *testing.T) {
	fixture := newMidTurnFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "first")
	takeUp(fixture.agent)
	command := domain.ToolAction{Kind: domain.ToolCommand}
	fixture.agent.events <- domain.ToolUse{ID: "bash1", Name: "Bash", Action: command}
	if err := chat.Send(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "second")
	fixture.agent.events <- domain.ToolResult{ToolUseID: "bash1", Kind: domain.ToolCommand}
	fixture.agent.events <- domain.MessageTaken{}
	fixture.agent.events <- domain.AgentText{Text: "both done"}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}

	updates := updatesUntil(t, chat, isTurnRecorded)
	var kinds []string
	for _, entry := range entriesOf(updates) {
		kinds = append(kinds, fmt.Sprintf("%T", entry))
	}
	want := []string{"domain.UserText", "domain.ToolCalled", "domain.ToolFinished", "domain.UserText", "domain.AgentReply", "domain.TurnRecorded"}
	if !slices.Equal(kinds, want) {
		t.Errorf("entries %v\nwant %v", kinds, want)
	}
	if second := entriesOf(updates)[3].(domain.UserText); second.Text != "second" {
		t.Errorf("taken %q", second.Text)
	}
	started := 0
	for _, update := range updates {
		if _, ok := update.(domain.TurnStarted); ok {
			started++
		}
	}
	if turns := chat.Turns(); started != 1 || len(turns) != 1 || turns[0].Before["api"] != "api-1" {
		t.Errorf("%d turns started, turns %+v", started, turns)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMessageNotTakenBeforeAnInterruptStartsTheNextTurn(t *testing.T) {
	fixture := newMidTurnFixture()
	fixture.snapshots.noChanges = true
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Send(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "first")
	takeUp(fixture.agent)
	if err := chat.Send(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	expectSent(t, fixture.agent, "second")
	if err := chat.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	expectInterrupt(t, fixture.agent)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnFailed}
	updatesUntil(t, chat, isTurnRecorded)

	takeUp(fixture.agent)
	expectUpdates(t, chat,
		domain.EntryAdded{Entry: domain.UserText{Text: "second", At: testTime}},
		domain.TurnStarted{Index: 2},
	)
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)
	// Sent during turn 1, so its send time says nothing about turn 2's start.
	if turns := chat.Turns(); len(turns) != 2 || turns[1].Before["api"] != "api-7" {
		t.Errorf("turns %+v", turns)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestPendingMessagesAreReported(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expectPending := func(want ...domain.PendingMessage) {
		t.Helper()
		if got := nextPending(t, chat); !slices.Equal(got, want) {
			t.Fatalf("pending %+v, want %+v", got, want)
		}
	}
	if err := chat.Send(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	expectPending(domain.PendingMessage{Text: "first", Sent: true})
	takeUp(fixture.agent)
	expectPending()
	comment := domain.ReviewComment{Repo: "api", Path: "x.go", Body: "why?"}
	if err := chat.SendReview(ctx, []domain.ReviewComment{comment}, "second"); err != nil {
		t.Fatal(err)
	}
	expectPending(domain.PendingMessage{Text: "second", Comments: 1})
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	expectPending(domain.PendingMessage{Text: "second", Comments: 1, Sent: true})
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestSubagentsAreIdentifiedInTheLog(t *testing.T) {
	fixture := newFixture()
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.ToolUse{ID: "agent1", Name: "Agent"}
	fixture.agent.events <- domain.SubagentStarted{ToolUseID: "agent1", AgentID: "a1"}
	var identified []domain.SubagentIdentified
	for _, update := range updatesUntil(t, chat, func(update domain.ChatUpdate) bool {
		added, isEntry := update.(domain.EntryAdded)
		_, isIdentified := added.Entry.(domain.SubagentIdentified)
		return isEntry && isIdentified
	}) {
		if added, isEntry := update.(domain.EntryAdded); isEntry {
			if entry, isIdentified := added.Entry.(domain.SubagentIdentified); isIdentified {
				identified = append(identified, entry)
			}
		}
	}
	if want := []domain.SubagentIdentified{{ToolUseID: "agent1", AgentID: "a1"}}; !reflect.DeepEqual(identified, want) {
		t.Errorf("identified %+v, want %+v", identified, want)
	}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeScopeDiffsTheSubagentsWorktreeFromItsForkPoint(t *testing.T) {
	fixture := newFixture()
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	worktree := &domain.AgentWorktree{Path: "/work/web/.claude/worktrees/agent-a1", Branch: "worktree-agent-a1"}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.ToolUse{ID: "agent1", Name: "Agent"}
	fixture.agent.events <- domain.SubagentStarted{ToolUseID: "agent1", AgentID: "a1", Worktree: worktree}
	fixture.agent.events <- domain.ToolUse{ID: "agent2", Name: "Agent"}
	fixture.agent.events <- domain.SubagentStarted{ToolUseID: "agent2", AgentID: "a2", Worktree: &domain.AgentWorktree{Path: "/elsewhere/agent-a2"}}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	updatesUntil(t, chat, isTurnRecorded)

	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeWorktree, Agent: "agent1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Repo != "web" || !strings.HasPrefix(files[0].NewPath, "fork(/work/web/.claude/worktrees/agent-a1)..peek-web-") {
		t.Errorf("files %+v", files)
	}
	for _, agent := range []string{"agent2", "nobody"} {
		if _, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeWorktree, Agent: agent}); !errors.Is(err, domain.ErrNoWorktree) {
			t.Errorf("%s: %v", agent, err)
		}
	}
	path, err := chat.FilePath(port.DiffScope{Kind: port.ScopeWorktree, Agent: "agent1"}, port.DiffTarget{Repo: "web", Path: "app.ts"})
	if err != nil || path != "/work/web/.claude/worktrees/agent-a1/app.ts" {
		t.Errorf("worktree file path %q, %v", path, err)
	}
	if _, err := chat.FilePath(port.DiffScope{Kind: port.ScopeWorktree, Agent: "nobody"}, port.DiffTarget{Repo: "web", Path: "app.ts"}); !errors.Is(err, domain.ErrNoWorktree) {
		t.Errorf("file path without a worktree: %v", err)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}
