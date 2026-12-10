package claudecode

import (
	"maps"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// ToolKind maps a Claude Code tool name to its kind.
func ToolKind(toolName string) domain.ToolKind {
	if server, _, isMCP := mcpTool(toolName); isMCP {
		if server == reviewServer {
			return domain.ToolReview
		}
		return domain.ToolMCP
	}
	switch toolName {
	case "Read":
		return domain.ToolRead
	case "Edit", "MultiEdit", "NotebookEdit":
		return domain.ToolEdit
	case "Write":
		return domain.ToolWrite
	case "Bash":
		return domain.ToolCommand
	case "Grep", "Glob":
		return domain.ToolSearch
	case "WebFetch":
		return domain.ToolFetch
	case "WebSearch":
		return domain.ToolWebSearch
	case "Agent", "Task":
		return domain.ToolSubagent
	case "AskUserQuestion":
		return domain.ToolQuestion
	}
	return domain.ToolOther
}

// DescribeTool reads a Claude Code tool call's input.
func DescribeTool(toolName string, input map[string]any) domain.ToolAction {
	text := func(key string) string {
		value, _ := input[key].(string)
		return value
	}
	action := domain.ToolAction{Kind: ToolKind(toolName)}
	switch toolName {
	case "Read":
		action.Path = text("file_path")
		offset, _ := input["offset"].(float64)
		limit, _ := input["limit"].(float64)
		if offset > 0 || limit > 0 {
			action.Lines = &domain.LineRange{Offset: int(offset), Limit: int(limit)}
		}
	case "Edit":
		action.Path = text("file_path")
		replaceAll, _ := input["replace_all"].(bool)
		action.Change = &domain.ProposedChange{Edits: []domain.TextEdit{{Old: text("old_string"), New: text("new_string"), ReplaceAll: replaceAll}}}
	case "MultiEdit":
		action.Path = text("file_path")
		if edits := multiEdits(input["edits"]); len(edits) > 0 {
			action.Change = &domain.ProposedChange{Edits: edits}
		}
	case "NotebookEdit":
		action.Path = text("notebook_path")
	case "Write":
		action.Path = text("file_path")
		action.Change = &domain.ProposedChange{Content: text("content")}
	case "Bash":
		action.Command = &domain.CommandCall{Command: text("command"), Description: text("description"), WorkDir: text("cwd")}
	case "Grep", "Glob":
		action.Path = text("path")
		search := &domain.SearchCall{Pattern: text("pattern")}
		for _, key := range []string{"glob", "type", "output_mode"} {
			if value := text(key); value != "" {
				if search.Filters == nil {
					search.Filters = map[string]string{}
				}
				search.Filters[key] = value
			}
		}
		action.Search = search
	case "WebFetch":
		action.Web = &domain.WebCall{URL: text("url")}
	case "WebSearch":
		action.Web = &domain.WebCall{Query: text("query")}
	case "Agent", "Task":
		background, _ := input["run_in_background"].(bool)
		action.Subagent = &domain.SubagentCall{
			AgentType:   text("subagent_type"),
			Description: text("description"),
			Prompt:      text("prompt"),
			Background:  background,
			OwnWorktree: text("isolation") == "worktree",
		}
	case "AskUserQuestion":
		action.Question = questionCall(input)
	}
	if server, tool, isMCP := mcpTool(toolName); isMCP {
		action.MCP = &domain.MCPCall{Server: server, Tool: tool}
	}
	return action
}

func multiEdits(raw any) []domain.TextEdit {
	rawEdits, _ := raw.([]any)
	var edits []domain.TextEdit
	for _, rawEdit := range rawEdits {
		edit, _ := rawEdit.(map[string]any)
		oldText, _ := edit["old_string"].(string)
		newText, _ := edit["new_string"].(string)
		replaceAll, _ := edit["replace_all"].(bool)
		edits = append(edits, domain.TextEdit{Old: oldText, New: newText, ReplaceAll: replaceAll})
	}
	return edits
}

// mcpTool splits an MCP tool name, mcp__<server>__<tool>.
func mcpTool(toolName string) (server, tool string, isMCP bool) {
	rest, isMCP := strings.CutPrefix(toolName, "mcp__")
	if !isMCP {
		return "", "", false
	}
	server, tool, _ = strings.Cut(rest, "__")
	return server, tool, server != ""
}

func questionCall(input map[string]any) *domain.QuestionCall {
	rawQuestions, _ := input["questions"].([]any)
	call := &domain.QuestionCall{}
	for _, rawQuestion := range rawQuestions {
		fields, _ := rawQuestion.(map[string]any)
		question := domain.Question{}
		question.Header, _ = fields["header"].(string)
		question.Text, _ = fields["question"].(string)
		question.MultiSelect, _ = fields["multiSelect"].(bool)
		rawOptions, _ := fields["options"].([]any)
		for _, rawOption := range rawOptions {
			optionFields, _ := rawOption.(map[string]any)
			option := domain.QuestionOption{}
			option.Label, _ = optionFields["label"].(string)
			option.Description, _ = optionFields["description"].(string)
			question.Options = append(question.Options, option)
		}
		call.Questions = append(call.Questions, question)
	}
	return call
}

// answeredInput is a question call's input with the user's answers, keyed
// by question text; claude joins a multi-select's labels with ", ".
func answeredInput(input map[string]any, answers [][]string) map[string]any {
	answered := maps.Clone(input)
	byQuestion := map[string]any{}
	for index, question := range questionCall(input).Questions {
		if index < len(answers) && len(answers[index]) > 0 {
			byQuestion[question.Text] = strings.Join(answers[index], ", ")
		}
	}
	answered["answers"] = byQuestion
	return answered
}
