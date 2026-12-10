package claudecode

import (
	"encoding/json"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// reviewServer is the MCP server butterbot hosts in the stream-json pipe:
// claude sends its JSON-RPC messages as mcp_message control requests and
// takes the answers as control responses, so it needs no socket.
const reviewServer = "butterbot"

const (
	replyToolName    = "reply_to_comment"
	annotateToolName = "annotate"
	resolveToolName  = "resolve"
)

var reviewMCPConfig = `{"mcpServers":{"` + reviewServer + `":{"type":"sdk","name":"` + reviewServer + `"}}}`

func reviewToolName(tool string) string {
	return "mcp__" + reviewServer + "__" + tool
}

func reviewToolNames() []string {
	return []string{reviewToolName(replyToolName), reviewToolName(annotateToolName), reviewToolName(resolveToolName)}
}

func reviewPrompt() string {
	return domain.ReviewToolsPrompt(reviewToolName(replyToolName), reviewToolName(annotateToolName), reviewToolName(resolveToolName))
}

var reviewTools = []map[string]any{
	{
		"name":        replyToolName,
		"description": "Reply to a review comment in its thread, shown on the commented lines. id is the comment's id, e.g. c3, or the id of a thread you opened.",
		"inputSchema": objectSchema(map[string]string{
			"id":   "The id of the review comment or thread.",
			"body": "The reply, in Markdown.",
		}, "id", "body"),
	},
	{
		"name":        annotateToolName,
		"description": "Open a thread on lines of a file, to point the user at them. It shows on the lines in the user's diff view.",
		"inputSchema": objectSchema(map[string]string{
			"repo":  "The repository's directory in your working directory, as review comments name it; empty for the only one.",
			"path":  "The file, relative to the repository.",
			"lines": `The lines in the file's current version: "12" or "12-15".`,
			"note":  "What the user should know about the lines, in Markdown.",
		}, "path", "lines", "note"),
	},
	{
		"name":        resolveToolName,
		"description": "Mark a review thread resolved once its point is settled.",
		"inputSchema": objectSchema(map[string]string{
			"id": "The id of the review comment or thread.",
		}, "id"),
	},
}

func objectSchema(properties map[string]string, required ...string) map[string]any {
	described := map[string]any{}
	for name, description := range properties {
		described[name] = map[string]any{"type": "string", "description": description}
	}
	return map[string]any{"type": "object", "properties": described, "required": required}
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type toolCallParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments"`
	Meta      struct {
		ToolUseID string `json:"claudecode/toolUseId"`
	} `json:"_meta"`
}

// reviewMessage answers the server's JSON-RPC messages, except a tool
// call, which becomes an event for the session to answer.
func (decoder *decoder) reviewMessage(requestID string, raw json.RawMessage) ([]domain.AgentEvent, any) {
	var request rpcMessage
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, controlError(requestID, "unreadable MCP message: "+err.Error())
	}
	if len(request.ID) == 0 {
		return nil, mcpAnswer(requestID, rpcResult(json.RawMessage("0"), map[string]any{}))
	}
	switch request.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(request.Params, &params)
		return nil, mcpAnswer(requestID, rpcResult(request.ID, map[string]any{
			"protocolVersion": params.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": reviewServer, "version": "1"},
		}))
	case "tools/list":
		return nil, mcpAnswer(requestID, rpcResult(request.ID, map[string]any{"tools": reviewTools}))
	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return nil, mcpAnswer(requestID, rpcError(request.ID, -32602, "invalid arguments: "+err.Error()))
		}
		call, known := reviewCall(params)
		if !known {
			return nil, mcpAnswer(requestID, rpcError(request.ID, -32602, "unknown tool "+params.Name))
		}
		if decoder.reviewCalled != nil {
			decoder.reviewCalled(requestID, request.ID)
		}
		return []domain.AgentEvent{domain.ReviewToolCalled{CallID: requestID, ToolUseID: params.Meta.ToolUseID, Call: call}}, nil
	}
	return nil, mcpAnswer(requestID, rpcError(request.ID, -32601, "method not found: "+request.Method))
}

func reviewCall(params toolCallParams) (domain.ReviewCall, bool) {
	arguments := params.Arguments
	switch params.Name {
	case replyToolName:
		return domain.ReviewCall{Kind: domain.ReviewReply, ThreadID: strings.TrimSpace(arguments["id"]), Body: arguments["body"]}, true
	case annotateToolName:
		return domain.ReviewCall{Kind: domain.ReviewAnnotate, Repo: arguments["repo"], Path: arguments["path"], Lines: arguments["lines"], Body: arguments["note"]}, true
	case resolveToolName:
		return domain.ReviewCall{Kind: domain.ReviewResolve, ThreadID: strings.TrimSpace(arguments["id"])}, true
	}
	return domain.ReviewCall{}, false
}

func toolCallAnswer(rpcID json.RawMessage, answer domain.ReviewToolAnswer) map[string]any {
	return rpcResult(rpcID, map[string]any{
		"content": []map[string]any{{"type": "text", "text": answer.Text}},
		"isError": answer.IsError,
	})
}

func rpcResult(rpcID json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": rpcID, "result": result}
}

func rpcError(rpcID json.RawMessage, code int, message string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": rpcID, "error": map[string]any{"code": code, "message": message}}
}

func mcpAnswer(requestID string, rpcResponse map[string]any) controlResponse {
	return controlSuccess(requestID, map[string]any{"mcp_response": rpcResponse})
}
