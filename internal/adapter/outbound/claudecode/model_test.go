package claudecode

import (
	"context"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// answerRequest waits for the session's control request and returns its ID.
func answerRequest(t *testing.T, sent <-chan map[string]any, subtype string) string {
	t.Helper()
	request := nextSent(t, sent)
	body, _ := request["request"].(map[string]any)
	if request["type"] != "control_request" || body["subtype"] != subtype {
		t.Fatalf("sent %v, want a %s request", request, subtype)
	}
	return request["request_id"].(string)
}

func TestSessionListsModelsOnce(t *testing.T) {
	process := newFakeProcess()
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")
	ctx := context.Background()

	type listed struct {
		models []domain.AgentModel
		err    error
	}
	results := make(chan listed, 1)
	go func() {
		models, err := session.Models(ctx)
		results <- listed{models, err}
	}()
	requestID := answerRequest(t, sent, "initialize")
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"other","response":{}}}`)
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+requestID+`","response":{"commands":[],"models":[`+
		`{"value":"default","resolvedModel":"claude-opus-5-5","displayName":"Default (recommended)","description":"Opus 5.5 · Best for everyday, complex tasks"},`+
		`{"value":"haiku","resolvedModel":"claude-haiku-5-5","displayName":"Haiku 5.5","description":"Fastest for quick answers"}]}}}`)
	result := <-results
	want := []domain.AgentModel{
		{ID: "default", Resolved: "claude-opus-5-5", Name: "Default (recommended)", Description: "Opus 5.5 · Best for everyday, complex tasks"},
		{ID: "haiku", Resolved: "claude-haiku-5-5", Name: "Haiku 5.5", Description: "Fastest for quick answers"},
	}
	if result.err != nil || len(result.models) != 2 || result.models[0] != want[0] || result.models[1] != want[1] {
		t.Fatalf("models %+v, %v", result.models, result.err)
	}

	again, err := session.Models(ctx)
	if err != nil || len(again) != 2 {
		t.Errorf("second listing %v, %v", again, err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if message, more := <-sent; more {
		t.Errorf("listed the models twice: %v", message)
	}
}

func TestSessionSetsModel(t *testing.T) {
	process := newFakeProcess()
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")
	ctx := context.Background()

	type set struct {
		resolved string
		err      error
	}
	results := make(chan set, 1)
	setModel := func(model string) {
		go func() {
			resolved, err := session.SetModel(ctx, model)
			results <- set{resolved, err}
		}()
	}

	setModel("haiku")
	request := nextSent(t, sent)
	if body := request["request"].(map[string]any); body["subtype"] != "set_model" || body["model"] != "haiku" {
		t.Fatalf("sent %v", request)
	}
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+request["request_id"].(string)+`","response":{"model":"claude-haiku-5-5"}}}`)
	if result := <-results; result.err != nil || result.resolved != "claude-haiku-5-5" {
		t.Errorf("set %+v", result)
	}

	setModel("nonsense")
	requestID := answerRequest(t, sent, "set_model")
	process.emit(t, `{"type":"control_response","response":{"subtype":"error","request_id":"`+requestID+`","error":"Model 'nonsense' not found"}}`)
	if result := <-results; result.err == nil || result.err.Error() != "Model 'nonsense' not found" {
		t.Errorf("unknown model %+v", result)
	}

	setModel("opus")
	answerRequest(t, sent, "set_model")
	process.stdoutWriter.Close()
	process.stderrWriter.Close()
	if result := <-results; result.err == nil {
		t.Error("no error once the agent stopped")
	}
	_ = session.Close()
}
