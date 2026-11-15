package chat

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// session runs one goroutine, the pump, that owns the turn state and is the
// only one publishing updates, so they keep the order things happened in.
// Callers hand it work through the inbox and never wait on it, as a caller
// blocked on the pump while the pump waits for that caller to read an
// update would deadlock.
type session struct {
	dependencies Dependencies
	workspace    domain.Workspace
	agent        port.AgentSession
	capabilities domain.AgentCapabilities
	history      []domain.ChatEntry
	updates      chan domain.ChatUpdate
	wake         chan struct{}
	done         chan struct{}
	exitErr      error

	mutex        sync.Mutex
	inbox        []command
	turns        []domain.Turn
	betweenTurns []domain.ChangesBetweenTurns
	permissions  map[string]domain.PermissionRequested
	release      func() error

	// Owned by the pump.
	sessionID  string
	toolStarts map[string]toolStart
	pending    []domain.ChatEntry
	queue      []message
	// sent holds messages the agent got but has not taken up yet, oldest first.
	sent    []message
	current *domain.Turn
	// originKnown tells whether the current turn is known to answer a
	// message or to be the agent's own.
	originKnown bool
	// turnsBegun counts TurnBegan events, so a taken message knows whether
	// a turn came in between since it was sent.
	turnsBegun int
	// backgroundBeforeTurn is the current turn's between-turns Background,
	// fixed at its start.
	backgroundBeforeTurn bool
	// takeWait invalidates a pending take grace when it changes.
	takeWait    int
	nextTurn    int
	nextComment int
	running     map[string]runningTask
	taskCount   int
	// backgroundSinceTurn is set when a background task ran since the last
	// turn ended.
	backgroundSinceTurn bool
	closing             bool
}

type toolStart struct {
	at              time.Time
	parentToolUseID string
	action          domain.ToolAction
}

type runningTask struct {
	task domain.Task
	// order keeps the tasks in the order they started.
	order int
}

type command interface{}

// message is what the user sends: text, review comments, or both.
type message struct {
	text     string
	comments []domain.ReviewComment
	// before is the snapshot taken when the message was sent.
	before     domain.SnapshotSet
	turnsBegun int
}

func (message message) entry(at time.Time) domain.ChatEntry {
	if len(message.comments) == 0 {
		return domain.UserText{Text: message.text, At: at}
	}
	return domain.UserComments{Comments: message.comments, Text: message.text, At: at}
}

type sendCommand struct{ message message }
type interruptCommand struct{}
type closeCommand struct{}
type killCommand struct{}
type closeGraceOverCommand struct{}
type takeGraceOverCommand struct{ takeWait int }
type answeredCommand struct{ entry domain.PermissionAnswered }

var _ port.ChatSession = (*session)(nil)

func startSession(dependencies Dependencies, workspace domain.Workspace, agent port.AgentSession,
	capabilities domain.AgentCapabilities, claim sessionClaim, history []domain.ChatEntry) *session {
	turns := domain.TurnsOf(history)
	nextTurn := 1
	if len(turns) > 0 {
		nextTurn = turns[len(turns)-1].Index + 1
	}
	session := &session{
		dependencies: dependencies,
		workspace:    workspace,
		agent:        agent,
		capabilities: capabilities,
		history:      history,
		updates:      make(chan domain.ChatUpdate, 64),
		wake:         make(chan struct{}, 1),
		done:         make(chan struct{}),
		turns:        turns,
		betweenTurns: betweenTurnsOf(history),
		permissions:  map[string]domain.PermissionRequested{},
		toolStarts:   map[string]toolStart{},
		release:      claim.release,
		sessionID:    claim.sessionID,
		nextTurn:     nextTurn,
		nextComment:  commentCount(history) + 1,
		running:      map[string]runningTask{},
	}
	go session.pump()
	return session
}

func (session *session) Workspace() domain.Workspace            { return session.workspace }
func (session *session) Capabilities() domain.AgentCapabilities { return session.capabilities }
func (session *session) History() []domain.ChatEntry            { return session.history }
func (session *session) Updates() <-chan domain.ChatUpdate      { return session.updates }

func (session *session) Turns() []domain.Turn {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	return slices.Clone(session.turns)
}

func (session *session) BetweenTurns() []domain.ChangesBetweenTurns {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	return slices.Clone(session.betweenTurns)
}

func betweenTurnsOf(history []domain.ChatEntry) []domain.ChangesBetweenTurns {
	var records []domain.ChangesBetweenTurns
	for _, entry := range history {
		if record, ok := entry.(domain.ChangesBetweenTurns); ok {
			records = append(records, record)
		}
	}
	return records
}

func commentCount(history []domain.ChatEntry) int {
	count := 0
	for _, entry := range history {
		if comments, ok := entry.(domain.UserComments); ok {
			count += len(comments.Comments)
		}
	}
	return count
}

func (session *session) Send(_ context.Context, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("empty message")
	}
	session.post(sendCommand{message: message{text: text}})
	return nil
}

func (session *session) SendReview(_ context.Context, comments []domain.ReviewComment, text string) error {
	if len(comments) == 0 && strings.TrimSpace(text) == "" {
		return errors.New("empty review")
	}
	session.post(sendCommand{message: message{text: text, comments: slices.Clone(comments)}})
	return nil
}

func (session *session) AnswerPermission(ctx context.Context, requestID string, decision domain.PermissionDecision) error {
	session.mutex.Lock()
	request, open := session.permissions[requestID]
	delete(session.permissions, requestID)
	session.mutex.Unlock()
	if !open {
		return fmt.Errorf("no open permission request %q", requestID)
	}
	if err := session.agent.AnswerPermission(ctx, requestID, decision); err != nil {
		return err
	}
	session.post(answeredCommand{entry: domain.PermissionAnswered{ToolUseID: request.ToolUseID, Tool: request.Tool, Allowed: decision.Allow}})
	return nil
}

func (session *session) Interrupt(ctx context.Context) error {
	session.post(interruptCommand{})
	if !session.capabilities.Interrupt {
		return nil
	}
	return session.agent.Interrupt(ctx)
}

// Close lets an interrupted turn finish recording its snapshot, drains the
// updates nobody reads any more and releases the session.
func (session *session) Close() error {
	session.post(closeCommand{})
	return session.finish()
}

func (session *session) Kill() error {
	session.post(killCommand{})
	return session.finish()
}

func (session *session) finish() error {
	for range session.updates {
	}
	<-session.done
	session.mutex.Lock()
	release := session.release
	session.release = nil
	session.mutex.Unlock()
	var releaseErr error
	if release != nil {
		releaseErr = release()
	}
	return errors.Join(session.exitErr, releaseErr)
}

func (session *session) post(command command) {
	session.mutex.Lock()
	session.inbox = append(session.inbox, command)
	session.mutex.Unlock()
	select {
	case session.wake <- struct{}{}:
	default:
	}
}

func (session *session) pump() {
	defer close(session.done)
	defer close(session.updates)
	ctx := context.Background()
	events := session.agent.Events()
	for events != nil {
		select {
		case event, open := <-events:
			if !open {
				events = nil
				break
			}
			if session.handleEvent(ctx, event) {
				events = nil
			}
		case <-session.wake:
			if session.handleInbox(ctx) {
				events = nil
			}
		}
	}
	if session.current != nil {
		session.recordTurn(ctx, domain.TurnEnded{Status: domain.TurnFailed, Result: "the agent stopped mid-turn"})
	}
	for len(session.sent) > 0 {
		session.dropSent("the agent stopped before taking the message")
	}
	session.exitErr = session.closeAgent()
	session.stopTasks()
	session.publish(domain.AgentStopped{Err: session.exitErr})
}

// closeAgent kills an agent that does not exit within ExitGrace of its
// input closing, e.g. as it waits for work it runs in the background.
func (session *session) closeAgent() error {
	closed := make(chan error, 1)
	go func() { closed <- session.agent.Close() }()
	timer := time.NewTimer(session.dependencies.ExitGrace)
	defer timer.Stop()
	select {
	case err := <-closed:
		return err
	case <-timer.C:
	}
	session.warn("the agent did not exit in time; killing it")
	if err := session.agent.Kill(); err != nil {
		session.warn("killing the agent: " + err.Error())
	}
	return <-closed
}

// handleInbox reports whether the agent was closed, ending the pump.
func (session *session) handleInbox(ctx context.Context) bool {
	session.mutex.Lock()
	commands := session.inbox
	session.inbox = nil
	session.mutex.Unlock()
	for _, command := range commands {
		switch command := command.(type) {
		case sendCommand:
			session.queue = append(session.queue, command.message)
		case interruptCommand:
			session.queue = nil
		case answeredCommand:
			session.log(command.entry)
		case closeCommand:
			session.closing = true
			session.queue = nil
			// Without a turn, the agent may still run background tasks or be
			// about to answer a sent message; an interrupt stops those.
			busy := session.current != nil || len(session.running) > 0 || len(session.sent) > 0
			if busy && session.capabilities.Interrupt {
				if err := session.agent.Interrupt(ctx); err != nil {
					session.warn("interrupting the agent: " + err.Error())
				}
			}
			if session.current != nil {
				time.AfterFunc(session.dependencies.CloseGrace, func() { session.post(closeGraceOverCommand{}) })
			}
		case killCommand:
			session.closing = true
			session.queue = nil
			if err := session.agent.Kill(); err != nil {
				session.warn("killing the agent: " + err.Error())
			}
			if session.current != nil {
				session.recordTurn(ctx, domain.TurnEnded{Status: domain.TurnFailed, Result: "stopped: the user quit"})
			}
		case takeGraceOverCommand:
			if command.takeWait == session.takeWait && session.current == nil && len(session.sent) > 0 {
				session.dropSent("message not delivered to the agent")
			}
		case closeGraceOverCommand:
			if session.current != nil {
				session.warn("the agent did not stop the turn in time")
				session.recordTurn(ctx, domain.TurnEnded{Status: domain.TurnFailed, Result: "closed before the turn ended"})
			}
		}
	}
	if session.closing && session.current == nil {
		return true
	}
	session.sendNext(ctx)
	return false
}

// handleEvent reports whether the agent is done, ending the pump.
func (session *session) handleEvent(ctx context.Context, event domain.AgentEvent) bool {
	if session.current != nil && !session.originKnown && decidesOrigin(event) {
		session.startTurn(ctx, true)
	}
	switch event := event.(type) {
	case domain.TurnBegan:
		session.beginTurn(ctx)
	case domain.MessageTaken:
		session.takeMessage(ctx)
	case domain.TaskChanged:
		session.changeTask(event.Task)
	case domain.SessionStarted:
		session.bind(event.SessionID)
		session.publish(domain.SessionBound{SessionID: event.SessionID, Model: event.Model})
	case domain.TextDelta:
		session.publish(domain.ReplyStreamed{Text: event.Text})
	case domain.ThinkingDelta:
		session.publish(domain.ThinkingStreamed{Text: event.Text})
	case domain.AgentText:
		session.log(domain.AgentReply{Text: event.Text, ParentToolUseID: event.ParentToolUseID})
	case domain.ToolUse:
		startedAt := session.dependencies.Now()
		session.toolStarts[event.ID] = toolStart{at: startedAt, parentToolUseID: event.ParentToolUseID, action: event.Action}
		session.log(domain.ToolCalled{ID: event.ID, Name: event.Name, Input: event.Input, Action: event.Action, ParentToolUseID: event.ParentToolUseID, At: startedAt})
	case domain.ToolResult:
		start := session.toolStarts[event.ToolUseID]
		delete(session.toolStarts, event.ToolUseID)
		if event.Edit == nil {
			event.Edit = session.locateEdit(ctx, start.action, event)
		}
		session.log(domain.NewToolFinished(event, start.at, session.dependencies.Now()))
	case domain.PermissionRequested:
		session.mutex.Lock()
		session.permissions[event.RequestID] = event
		session.mutex.Unlock()
		session.publish(domain.PermissionAsked{Request: event})
	case domain.TurnEnded:
		if session.current == nil {
			return false
		}
		session.recordTurn(ctx, event)
		if session.closing {
			session.queue = nil
			return true
		}
		if len(session.sent) > 0 {
			session.takeWait++
			takeWait := session.takeWait
			time.AfterFunc(session.dependencies.TakeGrace, func() { session.post(takeGraceOverCommand{takeWait: takeWait}) })
		}
		session.sendNext(ctx)
	case domain.AgentWarning:
		session.warn(event.Text)
	}
	return false
}

// locateEdit rebuilds the patch of an edit or write whose result lacks
// one, as a subagent's do: from the file as the edit left it. It reads
// only files inside the workspace.
func (session *session) locateEdit(ctx context.Context, action domain.ToolAction, result domain.ToolResult) *domain.FileEdit {
	if result.IsError || result.NotRun != "" || action.Change == nil || !session.insideWorkspace(action.Path) {
		return nil
	}
	switch action.Kind {
	case domain.ToolWrite:
		written := domain.WrittenFile(action.Path, action.Change.Content)
		return &written
	case domain.ToolEdit:
		if session.dependencies.Files == nil || len(action.Change.Edits) == 0 {
			return nil
		}
		content, err := session.dependencies.Files.ReadFile(ctx, action.Path)
		if err != nil {
			return nil
		}
		if located, found := domain.LocateEdits(action.Path, string(content), action.Change.Edits); found {
			return &located
		}
	}
	return nil
}

func (session *session) insideWorkspace(path string) bool {
	root := session.workspace.Root
	if root == "" || !filepath.IsAbs(path) {
		return false
	}
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, "../")
}

// decidesOrigin tells whether an event belongs to the turn's own content.
// Subagents and background tasks report during any turn, so their events
// say nothing about who started it. A permission request carries no parent:
// a subagent's may come first, and the main agent's follows its ToolUse.
func decidesOrigin(event domain.AgentEvent) bool {
	switch event := event.(type) {
	case domain.TextDelta, domain.ThinkingDelta, domain.TurnEnded:
		return true
	case domain.AgentText:
		return event.ParentToolUseID == ""
	case domain.AgentThinking:
		return event.ParentToolUseID == ""
	case domain.ToolUse:
		return event.ParentToolUseID == ""
	case domain.ToolResult:
		return event.ParentToolUseID == ""
	}
	return false
}

// sendNext sends one queued message at a time: the agent takes up sent
// messages in turns of its own timing, and the session pairs them with
// turns by order.
func (session *session) sendNext(ctx context.Context) {
	if session.current != nil || len(session.sent) > 0 || session.closing || len(session.queue) == 0 {
		return
	}
	next := session.queue[0]
	session.queue = session.queue[1:]
	text := next.text
	if len(next.comments) > 0 {
		next.comments = slices.Clone(next.comments)
		for index := range next.comments {
			next.comments[index].ID = fmt.Sprintf("c%d", session.nextComment)
			session.nextComment++
		}
		text = domain.RenderForAgent(next.comments, next.text)
	}
	next.before = session.snapshot(ctx)
	next.turnsBegun = session.turnsBegun
	if err := session.agent.Send(ctx, text); err != nil {
		session.log(next.entry(session.dependencies.Now()))
		session.warn("message not delivered to the agent: " + err.Error())
		return
	}
	session.sent = append(session.sent, next)
}

// dropSent logs the oldest sent message, so it is not lost, as one the
// agent will not answer.
func (session *session) dropSent(warning string) {
	dropped := session.sent[0]
	session.sent = session.sent[1:]
	session.log(dropped.entry(session.dependencies.Now()))
	session.warn(warning)
}

// beginTurn records the changes between turns only once the origin is
// known, as a taken message brings a snapshot of its own.
func (session *session) beginTurn(ctx context.Context) {
	if session.current != nil {
		return
	}
	session.turnsBegun++
	session.takeWait++
	session.backgroundBeforeTurn = session.backgroundSinceTurn || len(session.running) > 0
	session.backgroundSinceTurn = false
	session.current = &domain.Turn{Index: session.nextTurn, Before: session.snapshot(ctx)}
	session.originKnown = false
	session.nextTurn++
}

// takeMessage opens the turn when the agent reports a taken message
// without having begun a turn.
func (session *session) takeMessage(ctx context.Context) {
	if len(session.sent) == 0 {
		session.warn("the agent took up a message that was not sent")
		return
	}
	if session.current == nil {
		session.beginTurn(ctx)
	}
	taken := session.sent[0]
	session.sent = session.sent[1:]
	if session.originKnown {
		session.log(taken.entry(session.dependencies.Now()))
		return
	}
	// The send-time snapshot sees edits the agent made before the pump
	// handled TurnBegan, unless a turn of the agent's own ran in between.
	if taken.before != nil && session.turnsBegun == taken.turnsBegun+1 {
		session.current.Before = taken.before
	}
	session.recordBetweenTurns(ctx, session.current.Before)
	session.log(taken.entry(session.dependencies.Now()))
	session.originKnown = true
	session.publishTurnStarted()
}

func (session *session) startTurn(ctx context.Context, byAgent bool) {
	session.recordBetweenTurns(ctx, session.current.Before)
	session.originKnown = true
	session.current.ByAgent = byAgent
	session.publishTurnStarted()
}

func (session *session) publishTurnStarted() {
	session.publish(domain.TurnStarted{Index: session.current.Index, ByAgent: session.current.ByAgent})
}

// recordBetweenTurns logs what changed since the last turn ended. Snapshot
// commits carry their time, so equal worktrees may differ in commit id;
// only the diff tells.
func (session *session) recordBetweenTurns(ctx context.Context, before domain.SnapshotSet) {
	background := session.backgroundBeforeTurn
	session.mutex.Lock()
	turnCount := len(session.turns)
	var lastTurn domain.Turn
	if turnCount > 0 {
		lastTurn = session.turns[turnCount-1]
	}
	session.mutex.Unlock()
	if turnCount == 0 {
		return
	}
	var changedRanges []domain.DiffRange
	for _, diffRange := range rangesBetween(lastTurn.After, before) {
		if diffRange.From != diffRange.To {
			changedRanges = append(changedRanges, diffRange)
		}
	}
	if len(changedRanges) == 0 {
		return
	}
	record := domain.ChangesBetweenTurns{AfterTurn: lastTurn.Index, From: lastTurn.After, To: before, Background: background}
	files, err := session.parseRanges(ctx, changedRanges)
	if err != nil {
		session.warn(fmt.Sprintf("changes after turn %d: %v", lastTurn.Index, err))
	} else {
		if len(files) == 0 {
			return
		}
		stats := domain.StatsOf(files)
		record.Stats = &stats
	}
	session.mutex.Lock()
	session.betweenTurns = append(session.betweenTurns, record)
	session.mutex.Unlock()
	session.log(record)
}

func (session *session) changeTask(task domain.Task) {
	session.backgroundSinceTurn = true
	if task.Running() {
		entry, known := session.running[task.ID]
		if !known {
			session.taskCount++
			entry.order = session.taskCount
		}
		entry.task = task
		session.running[task.ID] = entry
	} else {
		delete(session.running, task.ID)
	}
	session.log(domain.TaskUpdated{Task: task, At: session.dependencies.Now()})
	running := make([]domain.Task, 0, len(session.running))
	for _, entry := range session.runningInOrder() {
		running = append(running, entry.task)
	}
	session.publish(domain.TasksChanged{Running: running})
}

func (session *session) runningInOrder() []runningTask {
	return slices.SortedFunc(maps.Values(session.running), func(first, second runningTask) int {
		return first.order - second.order
	})
}

// stopTasks ends the tasks of an agent that is gone; it reports no end
// for them itself.
func (session *session) stopTasks() {
	if len(session.running) == 0 {
		return
	}
	for _, entry := range session.runningInOrder() {
		stopped := entry.task
		stopped.Status = domain.TaskStopped
		session.log(domain.TaskUpdated{Task: stopped, At: session.dependencies.Now()})
	}
	clear(session.running)
	session.publish(domain.TasksChanged{Running: nil})
}

// forgetToolStarts drops the start times of calls that ended with the turn,
// keeping those of background tasks and of the calls their subagents make.
func (session *session) forgetToolStarts() {
	taskCalls := map[string]bool{}
	for _, entry := range session.running {
		if entry.task.ToolUseID != "" {
			taskCalls[entry.task.ToolUseID] = true
		}
	}
	belongsToTask := func(toolUseID string) bool {
		for seen := 0; toolUseID != "" && seen <= len(session.toolStarts); seen++ {
			if taskCalls[toolUseID] {
				return true
			}
			toolUseID = session.toolStarts[toolUseID].parentToolUseID
		}
		return false
	}
	maps.DeleteFunc(session.toolStarts, func(toolUseID string, _ toolStart) bool {
		return !belongsToTask(toolUseID)
	})
}

func (session *session) recordTurn(ctx context.Context, ended domain.TurnEnded) {
	if !session.originKnown {
		if len(session.sent) > 0 {
			session.dropSent("the agent stopped before taking the message")
		}
		session.startTurn(ctx, true)
	}
	turn := *session.current
	session.current = nil
	session.backgroundSinceTurn = len(session.running) > 0
	turn.Status, turn.Result, turn.CostUSD, turn.Duration = ended.Status, ended.Result, ended.CostUSD, ended.Duration
	turn.After = session.snapshot(ctx)
	session.forgetToolStarts()
	if files, err := session.turnDiff(ctx, turn); err != nil {
		session.warn(fmt.Sprintf("turn %d stats: %v", turn.Index, err))
	} else {
		stats := domain.StatsOf(files)
		turn.Stats = &stats
	}
	session.mutex.Lock()
	session.turns = append(session.turns, turn)
	session.mutex.Unlock()
	session.log(domain.TurnRecorded{Turn: turn})
}

// snapshot skips repos it cannot record; their diffs are then missing for
// the turn, which beats losing the turn.
func (session *session) snapshot(ctx context.Context) domain.SnapshotSet {
	snapshots := domain.SnapshotSet{}
	for _, repo := range session.workspace.Repos {
		commit, err := session.dependencies.Snapshots.Take(ctx, repo)
		if err != nil {
			session.warn(fmt.Sprintf("snapshot of %s: %v", repo.Name, err))
			continue
		}
		snapshots[repo.Name] = commit
	}
	return snapshots
}

// bind logs under the session the agent reports. A new session learns its
// id only then, so entries wait in pending until it arrives.
func (session *session) bind(sessionID string) {
	if sessionID == session.sessionID {
		return
	}
	if err := domain.ValidateSessionID(sessionID); err != nil {
		session.warn(fmt.Sprintf("session %q: %v; the chat is not logged", sessionID, err))
		return
	}
	release, err := session.dependencies.Conversations.Lock(sessionID)
	if err != nil {
		session.warn(fmt.Sprintf("session %s: %v; the chat is not logged", sessionID, err))
		return
	}
	session.mutex.Lock()
	previousRelease := session.release
	session.release = release
	session.mutex.Unlock()
	if previousRelease != nil {
		if err := previousRelease(); err != nil {
			session.warn("releasing the previous session: " + err.Error())
		}
	}
	session.sessionID = sessionID
	pending := session.pending
	session.pending = nil
	for _, entry := range pending {
		session.persist(entry)
	}
}

func (session *session) log(entry domain.ChatEntry) {
	if session.sessionID == "" {
		session.pending = append(session.pending, entry)
	} else {
		session.persist(entry)
	}
	session.publish(domain.EntryAdded{Entry: entry})
}

func (session *session) persist(entry domain.ChatEntry) {
	if err := session.dependencies.Conversations.Append(session.sessionID, entry); err != nil {
		session.publish(domain.ChatWarning{Text: "logging the chat: " + err.Error()})
	}
}

func (session *session) warn(text string) {
	session.publish(domain.ChatWarning{Text: text})
}

func (session *session) publish(update domain.ChatUpdate) {
	session.updates <- update
}
