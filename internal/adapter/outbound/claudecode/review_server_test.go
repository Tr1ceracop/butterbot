package claudecode

import (
	"context"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// The messages are claude 2.1's, from a session with the sdk server.
func TestReviewServerAnswersClaude(t *testing.T) {
	process := newFakeProcess()
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")

	mcpResponse := func() map[string]any {
		t.Helper()
		message := nextSent(t, sent)
		response := message["response"].(map[string]any)
		if response["subtype"] != "success" {
			t.Fatalf("answered %v", message)
		}
		return response["response"].(map[string]any)["mcp_response"].(map[string]any)
	}

	process.emit(t, `{"type":"control_request","request_id":"m1","request":{"subtype":"mcp_message","server_name":"butterbot","message":{"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.329"}},"jsonrpc":"2.0","id":0}}}`)
	initialized := mcpResponse()
	if result := initialized["result"].(map[string]any); result["protocolVersion"] != "2025-11-25" || result["capabilities"].(map[string]any)["tools"] == nil {
		t.Errorf("initialize answered %v", initialized)
	}
	process.emit(t, `{"type":"control_request","request_id":"m2","request":{"subtype":"mcp_message","server_name":"butterbot","message":{"jsonrpc":"2.0","method":"notifications/initialized"}}}`)
	mcpResponse()
	process.emit(t, `{"type":"control_request","request_id":"m3","request":{"subtype":"mcp_message","server_name":"butterbot","message":{"method":"tools/list","jsonrpc":"2.0","id":1}}}`)
	var names []string
	for _, tool := range mcpResponse()["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	if want := []string{"reply_to_comment", "annotate", "resolve"}; !reflect.DeepEqual(names, want) {
		t.Errorf("tools %q, want %q", names, want)
	}

	process.emit(t, `{"type":"control_request","request_id":"m4","request":{"subtype":"mcp_message","server_name":"butterbot","message":{"method":"tools/call","params":{"name":"reply_to_comment","arguments":{"id":"c1","body":"hello"},"_meta":{"claudecode/toolUseId":"toolu_01","progressToken":2}},"jsonrpc":"2.0","id":2}}}`)
	called := nextEvent(t, session.Events())
	want := domain.ReviewToolCalled{CallID: "m4", ToolUseID: "toolu_01", Call: domain.ReviewCall{Kind: domain.ReviewReply, ThreadID: "c1", Body: "hello"}}
	if !reflect.DeepEqual(called, want) {
		t.Fatalf("event %#v, want %#v", called, want)
	}
	if err := session.AnswerReviewTool(context.Background(), "m4", domain.ReviewToolAnswer{Text: "no such thread", IsError: true}); err != nil {
		t.Fatal(err)
	}
	answer := mcpResponse()
	result := answer["result"].(map[string]any)
	if answer["id"] != float64(2) || result["isError"] != true || result["content"].([]any)[0].(map[string]any)["text"] != "no such thread" {
		t.Errorf("tool call answered %v", answer)
	}
	if err := session.AnswerReviewTool(context.Background(), "m4", domain.ReviewToolAnswer{}); err == nil {
		t.Error("answered a call twice")
	}

	process.emit(t, `{"type":"control_request","request_id":"m5","request":{"subtype":"mcp_message","server_name":"other","message":{"method":"tools/list","jsonrpc":"2.0","id":1}}}`)
	if response := nextSent(t, sent)["response"].(map[string]any); response["subtype"] != "error" {
		t.Errorf("another server's message answered %v", response)
	}
	if ToolKind("mcp__butterbot__resolve") != domain.ToolReview || ToolKind("mcp__other__resolve") != domain.ToolMCP {
		t.Error("review tools not told from other MCP tools")
	}
}
