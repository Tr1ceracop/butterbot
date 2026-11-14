package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// groupHintColumn keeps the ▸ hint near the summary on wide terminals.
const groupHintColumn = 80

type callStatus int

const (
	callDone callStatus = iota
	callRunning
	callFailed
	callDenied
	callInterrupted
)

type toolCall struct {
	called   domain.ToolCalled
	finished *domain.ToolFinished
	// stopped marks a call left without result by an ended turn or agent.
	stopped bool
	// subagentCalls are the calls of the subagent this call started.
	subagentCalls []*toolCall
	itemIndex     int
}

func (call *toolCall) status() callStatus {
	finished := call.finished
	switch {
	case finished == nil && call.stopped:
		return callInterrupted
	case finished == nil:
		return callRunning
	case finished.NotRun == domain.NotRunDenied:
		return callDenied
	case finished.NotRun == domain.NotRunInterrupted, finished.Bash != nil && finished.Bash.Interrupted:
		return callInterrupted
	case finished.IsError:
		return callFailed
	}
	return callDone
}

func (call *toolCall) isSubagent() bool {
	return call.called.Name == "Agent" || call.called.Name == "Task"
}

// subagentRunning also covers a background subagent, whose call returns at
// once while its own calls go on.
func (call *toolCall) subagentRunning() bool {
	if call.status() == callRunning {
		return true
	}
	return slices.ContainsFunc(call.subagentCalls, func(subagentCall *toolCall) bool {
		return subagentCall.status() == callRunning
	})
}

// toolGroup is a run of tool calls between two pieces of Claude's text.
type toolGroup struct {
	calls []*toolCall
}

func (group *toolGroup) running() bool {
	return slices.ContainsFunc(group.calls, (*toolCall).subagentRunning)
}

// statuses holds every status in the group, subagents' calls included.
func (group *toolGroup) statuses() map[callStatus]bool {
	statuses := map[callStatus]bool{}
	for _, call := range group.calls {
		statuses[call.status()] = true
		for _, subagentCall := range call.subagentCalls {
			statuses[subagentCall.status()] = true
		}
	}
	return statuses
}

// renderGroup ends in ▸, which ctrl+o follows, or ◂ when the Tools tab
// shows one of the group's calls.
func renderGroup(group *toolGroup, width int, spinnerFrame string, marked bool) string {
	icon := toolStyle.Render("⚙")
	if group.running() {
		icon = toolStyle.Render(spinnerFrame)
	}
	statuses := group.statuses()
	var markers string
	for _, marker := range []struct {
		status callStatus
		symbol string
	}{{callFailed, "✗"}, {callDenied, "⊘"}, {callInterrupted, "■"}} {
		if statuses[marker.status] {
			markers += " " + errorStyle.Render(marker.symbol)
		}
	}
	hint := dimStyle.Render("▸")
	if marked {
		hint = toolStyle.Bold(true).Render("◂")
	}
	room := width - 2 - lipgloss.Width(markers) - 3
	line := icon + " " + truncate(groupSummary(group), room) + markers
	gap := max(min(width, groupHintColumn)-lipgloss.Width(line)-1, 2)
	return line + strings.Repeat(" ", gap) + hint
}

// callKind is how a group's summary counts a tool: "<verb> N <noun>".
// Calls of one kind and of tools without a kind are counted per name.
type callKind struct {
	verb, singular, plural string
}

var callKinds = map[string]callKind{
	"Read":         {"read", "file", "files"},
	"Edit":         {"edited", "file", "files"},
	"MultiEdit":    {"edited", "file", "files"},
	"NotebookEdit": {"edited", "file", "files"},
	"Write":        {"wrote", "file", "files"},
	"Bash":         {"ran", "command", "commands"},
	"Grep":         {"searched", "pattern", "patterns"},
	"Glob":         {"searched", "pattern", "patterns"},
	"WebFetch":     {"fetched", "page", "pages"},
	"WebSearch":    {"ran", "web search", "web searches"},
	"Agent":        {"ran", "subagent", "subagents"},
	"Task":         {"ran", "subagent", "subagents"},
}

type tally struct {
	key   string
	calls []*toolCall
}

// groupSummary counts the group's calls by kind, in order of first use:
// "Read 2 files, edited 1, ran 1 subagent (Explore), 3 calls to atlassian".
func groupSummary(group *toolGroup) string {
	var tallies []*tally
	for _, call := range group.calls {
		key := tallyKey(call.called.Name)
		index := slices.IndexFunc(tallies, func(existing *tally) bool { return existing.key == key })
		if index < 0 {
			tallies = append(tallies, &tally{key: key})
			index = len(tallies) - 1
		}
		tallies[index].calls = append(tallies[index].calls, call)
	}
	phrases := make([]string, 0, len(tallies))
	nounsUsed := map[string]bool{}
	for _, counted := range tallies {
		phrases = append(phrases, tallyPhrase(counted, nounsUsed))
	}
	summary := strings.Join(phrases, ", ")
	if summary == "" {
		return summary
	}
	return strings.ToUpper(summary[:1]) + summary[1:]
}

func tallyKey(toolName string) string {
	if server, isMCP := mcpServer(toolName); isMCP {
		return "mcp:" + server
	}
	if kind, known := callKinds[toolName]; known {
		return kind.verb + " " + kind.plural
	}
	return "tool:" + toolName
}

// mcpServer reads the server from an MCP tool name, mcp__<server>__<tool>.
func mcpServer(toolName string) (string, bool) {
	rest, isMCP := strings.CutPrefix(toolName, "mcp__")
	if !isMCP {
		return "", false
	}
	server, _, _ := strings.Cut(rest, "__")
	return server, server != ""
}

func tallyPhrase(counted *tally, nounsUsed map[string]bool) string {
	count := len(counted.calls)
	toolName := counted.calls[0].called.Name
	if server, isMCP := mcpServer(toolName); isMCP {
		return fmt.Sprintf("%d %s to %s", count, plural(count, "call", "calls"), server)
	}
	kind, known := callKinds[toolName]
	if !known {
		if count == 1 {
			return "used " + toolName
		}
		return fmt.Sprintf("used %s %d times", toolName, count)
	}
	phrase := fmt.Sprintf("%s %d", kind.verb, count)
	// "Read 2 files, edited 1": a noun said once covers what follows.
	if !nounsUsed[kind.singular] {
		phrase += " " + plural(count, kind.singular, kind.plural)
		nounsUsed[kind.singular] = true
	}
	if counted.calls[0].isSubagent() {
		phrase += subagentDetail(counted.calls)
	}
	return phrase
}

// subagentDetail names the subagent types and, while some run, how many
// calls those made so far.
func subagentDetail(calls []*toolCall) string {
	var details []string
	runningCalls := 0
	anyRunning := false
	for _, call := range calls {
		if subagentType, _ := call.called.Input["subagent_type"].(string); subagentType != "" && !slices.Contains(details, subagentType) {
			details = append(details, subagentType)
		}
		if call.subagentRunning() {
			anyRunning = true
			runningCalls += len(call.subagentCalls)
		}
	}
	if anyRunning {
		details = append(details, fmt.Sprintf("%d %s", runningCalls, plural(runningCalls, "call", "calls")))
	}
	if len(details) == 0 {
		return ""
	}
	return " (" + strings.Join(details, ", ") + ")"
}

func plural(count int, singular, pluralForm string) string {
	if count == 1 {
		return singular
	}
	return pluralForm
}
