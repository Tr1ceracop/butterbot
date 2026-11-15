package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type session struct {
	process       port.Process
	workspaceRoot string
	events        chan domain.AgentEvent
	done          chan struct{}
	exitErr       error

	writeMutex sync.Mutex
	closeOnce  sync.Once

	pendingMutex sync.Mutex
	// pendingInputs keeps each open permission request's tool input, which
	// an allow has to send back.
	pendingInputs map[string]map[string]any

	requestCounter atomic.Int64
}

func startSession(process port.Process, workspaceRoot string) *session {
	session := &session{
		workspaceRoot: workspaceRoot,
		process:       process,
		events:        make(chan domain.AgentEvent),
		done:          make(chan struct{}),
		pendingInputs: map[string]map[string]any{},
	}
	go session.run()
	return session
}

func (session *session) Events() <-chan domain.AgentEvent {
	return session.events
}

func (session *session) run() {
	defer close(session.done)
	defer close(session.events)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		scanner := bufio.NewScanner(session.process.Stderr())
		for scanner.Scan() {
			session.events <- domain.AgentWarning{Text: scanner.Text()}
		}
		// A line beyond the scanner's limit stops it; claude must not block
		// on a full stderr pipe.
		_, _ = io.Copy(io.Discard, session.process.Stderr())
	}()
	session.readStdout()
	<-stderrDone
	session.exitErr = session.process.Wait()
	session.events <- domain.AgentExited{Err: session.exitErr}
}

// readStdout uses a bufio.Reader, as lines such as tool results can exceed
// any fixed scanner buffer.
func (session *session) readStdout() {
	reader := bufio.NewReader(session.process.Stdout())
	decoder := decoder{workspaceRoot: session.workspaceRoot}
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 1 {
			session.handleLine(&decoder, line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				session.events <- domain.AgentWarning{Text: "reading agent output: " + err.Error()}
			}
			return
		}
	}
}

func (session *session) handleLine(decoder *decoder, line []byte) {
	events, reply, err := decoder.decode(line)
	if err != nil {
		session.events <- domain.AgentWarning{Text: err.Error()}
		return
	}
	if reply != nil {
		if err := session.write(reply); err != nil {
			session.events <- domain.AgentWarning{Text: "answering the agent: " + err.Error()}
		}
	}
	for _, event := range events {
		if request, ok := event.(domain.PermissionRequested); ok {
			session.pendingMutex.Lock()
			session.pendingInputs[request.RequestID] = request.Input
			session.pendingMutex.Unlock()
		}
		session.events <- event
	}
}

func (session *session) Send(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return session.write(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	})
}

func (session *session) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return session.write(map[string]any{
		"type":       "control_request",
		"request_id": "butterbot-" + strconv.FormatInt(session.requestCounter.Add(1), 10),
		"request":    map[string]any{"subtype": "interrupt"},
	})
}

func (session *session) AnswerPermission(ctx context.Context, requestID string, decision domain.PermissionDecision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	session.pendingMutex.Lock()
	input, pending := session.pendingInputs[requestID]
	delete(session.pendingInputs, requestID)
	session.pendingMutex.Unlock()
	if !pending {
		return fmt.Errorf("no open permission request %q", requestID)
	}
	response := map[string]any{"behavior": "allow", "updatedInput": input}
	if !decision.Allow {
		reason := decision.Reason
		if reason == "" {
			reason = "The user denied this tool use."
		}
		response = map[string]any{"behavior": "deny", "message": reason}
	}
	return session.write(controlSuccess(requestID, response))
}

// Close ends claude's input, so it exits after the current turn, and drains
// the events nobody reads any more.
func (session *session) Close() error {
	session.closeOnce.Do(func() {
		session.writeMutex.Lock()
		_ = session.process.Stdin().Close()
		session.writeMutex.Unlock()
	})
	for range session.events {
	}
	<-session.done
	return session.exitErr
}

func (session *session) Kill() error {
	return session.process.Kill()
}

func (session *session) write(value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	session.writeMutex.Lock()
	defer session.writeMutex.Unlock()
	_, err = session.process.Stdin().Write(append(encoded, '\n'))
	return err
}
