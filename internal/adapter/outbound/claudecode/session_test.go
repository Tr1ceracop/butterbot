package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// fakeProcess plays claude: the test writes its stdout and stderr and reads
// what the session sends to its stdin.
type fakeProcess struct {
	stdinReader  *io.PipeReader
	stdinWriter  *io.PipeWriter
	stdoutReader *io.PipeReader
	stdoutWriter *io.PipeWriter
	stderrReader *io.PipeReader
	stderrWriter *io.PipeWriter
	exitErr      error
}

func newFakeProcess() *fakeProcess {
	process := &fakeProcess{}
	process.stdinReader, process.stdinWriter = io.Pipe()
	process.stdoutReader, process.stdoutWriter = io.Pipe()
	process.stderrReader, process.stderrWriter = io.Pipe()
	return process
}

func (process *fakeProcess) Stdin() io.WriteCloser { return process.stdinWriter }
func (process *fakeProcess) Stdout() io.Reader     { return process.stdoutReader }
func (process *fakeProcess) Stderr() io.Reader     { return process.stderrReader }
func (process *fakeProcess) Wait() error           { return process.exitErr }

func (process *fakeProcess) Kill() error {
	process.exitErr = &port.ExitError{Code: -1}
	process.stdoutWriter.Close()
	process.stderrWriter.Close()
	return nil
}

// exitOnStdinClose ends the process once the session closes its input, as
// claude does.
func (process *fakeProcess) exitOnStdinClose(sent chan<- map[string]any) {
	scanner := bufio.NewScanner(process.stdinReader)
	for scanner.Scan() {
		var message map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			panic(err)
		}
		sent <- message
	}
	close(sent)
	process.stdoutWriter.Close()
	process.stderrWriter.Close()
}

func (process *fakeProcess) emit(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(process.stdoutWriter, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

func nextEvent(t *testing.T, events <-chan domain.AgentEvent) domain.AgentEvent {
	t.Helper()
	select {
	case event, open := <-events:
		if !open {
			t.Fatal("events closed early")
		}
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return nil
}

func nextSent(t *testing.T, sent <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case message := <-sent:
		return message
	case <-time.After(5 * time.Second):
		t.Fatal("nothing sent")
	}
	return nil
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestSessionRoundTrip(t *testing.T) {
	process := newFakeProcess()
	process.exitErr = &port.ExitError{Code: 1}
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")
	ctx := context.Background()

	if err := session.Send(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if got := asJSON(t, nextSent(t, sent)); got != `{"message":{"content":[{"text":"hello","type":"text"}],"role":"user"},"type":"user"}` {
		t.Errorf("sent %s", got)
	}

	process.emit(t, `{"type":"system","subtype":"init","session_id":"s1","model":"m"}`)
	if event := nextEvent(t, session.Events()); event != (domain.SessionStarted{SessionID: "s1", Model: "m"}) {
		t.Errorf("event %+v", event)
	}
	if event := nextEvent(t, session.Events()); event != (domain.TurnBegan{}) {
		t.Errorf("event after session %+v", event)
	}

	process.emit(t, `{"type":"control_request","request_id":"p1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"},"tool_use_id":"t1"}}`)
	request := nextEvent(t, session.Events()).(domain.PermissionRequested)
	if request.RequestID != "p1" || request.Tool != "Bash" {
		t.Errorf("request %+v", request)
	}
	if err := session.AnswerPermission(ctx, "p1", domain.PermissionDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	want := `{"response":{"request_id":"p1","response":{"behavior":"allow","updatedInput":{"command":"ls"}},"subtype":"success"},"type":"control_response"}`
	if got := asJSON(t, nextSent(t, sent)); got != want {
		t.Errorf("allow\n got %s\nwant %s", got, want)
	}
	if err := session.AnswerPermission(ctx, "p1", domain.PermissionDecision{}); err == nil {
		t.Error("answered the same request twice")
	}

	process.emit(t, `{"type":"control_request","request_id":"p2","request":{"subtype":"can_use_tool","tool_name":"Write","input":{}}}`)
	nextEvent(t, session.Events())
	if err := session.AnswerPermission(ctx, "p2", domain.PermissionDecision{Reason: "not now"}); err != nil {
		t.Fatal(err)
	}
	want = `{"response":{"request_id":"p2","response":{"behavior":"deny","message":"not now"},"subtype":"success"},"type":"control_response"}`
	if got := asJSON(t, nextSent(t, sent)); got != want {
		t.Errorf("deny\n got %s\nwant %s", got, want)
	}

	process.emit(t, `{"type":"control_request","request_id":"m1","request":{"subtype":"mcp_message"}}`)
	if reply := nextSent(t, sent); reply["type"] != "control_response" || reply["response"].(map[string]any)["subtype"] != "error" {
		t.Errorf("unknown control request answered with %v", reply)
	}

	if err := session.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	interrupt := nextSent(t, sent)
	if interrupt["type"] != "control_request" || interrupt["request"].(map[string]any)["subtype"] != "interrupt" || interrupt["request_id"] == "" {
		t.Errorf("interrupt %v", interrupt)
	}

	process.emit(t, "not json")
	if _, ok := nextEvent(t, session.Events()).(domain.AgentWarning); !ok {
		t.Error("garbage did not become a warning")
	}
	if _, err := io.WriteString(process.stderrWriter, "something odd\n"); err != nil {
		t.Fatal(err)
	}
	if event := nextEvent(t, session.Events()); event != (domain.AgentWarning{Text: "something odd"}) {
		t.Errorf("stderr event %+v", event)
	}

	var exitError *port.ExitError
	if err := session.Close(); !errors.As(err, &exitError) || exitError.Code != 1 {
		t.Errorf("close returned %v", err)
	}
	if _, open := <-session.Events(); open {
		t.Error("events still open after close")
	}
}

func TestSessionReportsExit(t *testing.T) {
	process := newFakeProcess()
	session := startSession(process, "")
	process.stdoutWriter.Close()
	process.stderrWriter.Close()

	if event := nextEvent(t, session.Events()); event != (domain.AgentExited{}) {
		t.Errorf("event %+v", event)
	}
	if _, open := <-session.Events(); open {
		t.Error("events open after exit")
	}
	if err := session.Close(); err != nil {
		t.Errorf("close %v", err)
	}
}

func TestSessionKillEndsTheAgentWithoutItsInputClosing(t *testing.T) {
	process := newFakeProcess()
	session := startSession(process, "")

	if err := session.Kill(); err != nil {
		t.Fatal(err)
	}
	exited, ok := nextEvent(t, session.Events()).(domain.AgentExited)
	if exitError, isExit := errors.AsType[*port.ExitError](exited.Err); !ok || !isExit || exitError.Code != -1 {
		t.Errorf("exit event %+v", exited)
	}
	if err := session.Close(); err == nil {
		t.Error("close after kill reported no exit error")
	}
}

// The request is as Claude Code 2.1.322 sent it; the CLI accepted the
// answers in this shape and handed them to the model.
func TestQuestionAnswersGoBackInTheInput(t *testing.T) {
	process := newFakeProcess()
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")
	ctx := context.Background()

	process.emit(t, `{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","display_name":"AskUserQuestion","input":{"questions":[{"question":"Which color?","header":"Color","options":[{"label":"Red","description":"Warm"},{"label":"Blue","description":"Cold"}],"multiSelect":false},{"question":"Which fruits?","header":"Fruits","options":[{"label":"Apple","description":""},{"label":"Pear","description":""},{"label":"Plum","description":""}],"multiSelect":true}]},"tool_use_id":"t1","requires_user_interaction":true}}`)
	request := nextEvent(t, session.Events()).(domain.PermissionRequested)
	want := &domain.QuestionCall{Questions: []domain.Question{
		{Header: "Color", Text: "Which color?", Options: []domain.QuestionOption{{Label: "Red", Description: "Warm"}, {Label: "Blue", Description: "Cold"}}},
		{Header: "Fruits", Text: "Which fruits?", MultiSelect: true, Options: []domain.QuestionOption{{Label: "Apple"}, {Label: "Pear"}, {Label: "Plum"}}},
	}}
	if request.Action.Kind != domain.ToolQuestion || !reflect.DeepEqual(request.Action.Question, want) {
		t.Fatalf("action %+v", request.Action)
	}
	decision := domain.PermissionDecision{Allow: true, Answers: [][]string{{"Blue"}, {"Apple", "Plum"}}}
	if err := session.AnswerPermission(ctx, "q1", decision); err != nil {
		t.Fatal(err)
	}
	response := nextSent(t, sent)["response"].(map[string]any)["response"].(map[string]any)
	input := response["updatedInput"].(map[string]any)
	wantAnswers := map[string]any{"Which color?": "Blue", "Which fruits?": "Apple, Plum"}
	if response["behavior"] != "allow" || !reflect.DeepEqual(input["answers"], wantAnswers) || input["questions"] == nil {
		t.Errorf("response %v", response)
	}
	if _, kept := request.Input["answers"]; kept {
		t.Error("answers written into the request's own input")
	}
}
