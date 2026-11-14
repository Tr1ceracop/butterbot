package chat

import (
	"context"
	"errors"
	"fmt"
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

	mutex       sync.Mutex
	inbox       []command
	turns       []domain.Turn
	permissions map[string]domain.PermissionRequested
	release     func() error

	// Owned by the pump.
	sessionID string
	// toolStarts holds when each running tool call started.
	toolStarts map[string]time.Time
	pending    []domain.ChatEntry
	queue      []message
	current    *domain.Turn
	nextTurn   int
	closing    bool
}

type command interface{}

// message is what the user sends: text, review comments, or both.
type message struct {
	text     string
	comments []domain.ReviewComment
}

type sendCommand struct{ message message }
type interruptCommand struct{}
type closeCommand struct{}
type killCommand struct{}
type closeGraceOverCommand struct{}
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
		permissions:  map[string]domain.PermissionRequested{},
		toolStarts:   map[string]time.Time{},
		release:      claim.release,
		sessionID:    claim.sessionID,
		nextTurn:     nextTurn,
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
	session.exitErr = session.closeAgent()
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
			if session.current != nil {
				if session.capabilities.Interrupt {
					if err := session.agent.Interrupt(ctx); err != nil {
						session.warn("interrupting the agent: " + err.Error())
					}
				}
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
	session.startNextTurn(ctx)
	return false
}

// handleEvent reports whether the agent is done, ending the pump.
func (session *session) handleEvent(ctx context.Context, event domain.AgentEvent) bool {
	switch event := event.(type) {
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
		session.toolStarts[event.ID] = startedAt
		session.log(domain.ToolCalled{ID: event.ID, Name: event.Name, Input: event.Input, Action: event.Action, ParentToolUseID: event.ParentToolUseID, At: startedAt})
	case domain.ToolResult:
		startedAt := session.toolStarts[event.ToolUseID]
		delete(session.toolStarts, event.ToolUseID)
		session.log(domain.NewToolFinished(event, startedAt, session.dependencies.Now()))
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
		session.startNextTurn(ctx)
	case domain.AgentWarning:
		session.warn(event.Text)
	}
	return false
}

func (session *session) startNextTurn(ctx context.Context) {
	if session.current != nil || session.closing || len(session.queue) == 0 {
		return
	}
	next := session.queue[0]
	session.queue = session.queue[1:]
	session.current = &domain.Turn{Index: session.nextTurn, Before: session.snapshot(ctx)}
	session.nextTurn++
	text := next.text
	if len(next.comments) == 0 {
		session.log(domain.UserText{Text: next.text, At: session.dependencies.Now()})
	} else {
		comments := slices.Clone(next.comments)
		for index := range comments {
			comments[index].ID = fmt.Sprintf("c%d-%d", session.current.Index, index+1)
		}
		session.log(domain.UserComments{Comments: comments, Text: next.text, At: session.dependencies.Now()})
		text = domain.RenderForAgent(comments, next.text)
	}
	session.publish(domain.TurnStarted{Index: session.current.Index})
	if err := session.agent.Send(ctx, text); err != nil {
		session.warn("sending to the agent: " + err.Error())
		session.recordTurn(ctx, domain.TurnEnded{Status: domain.TurnFailed, Result: err.Error()})
	}
}

func (session *session) recordTurn(ctx context.Context, ended domain.TurnEnded) {
	turn := *session.current
	session.current = nil
	turn.Status, turn.Result, turn.CostUSD, turn.Duration = ended.Status, ended.Result, ended.CostUSD, ended.Duration
	turn.After = session.snapshot(ctx)
	clear(session.toolStarts)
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
