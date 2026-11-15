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
	// task is the background task the call started, nil for none.
	task *domain.Task
	// subagentCalls are the calls of the subagent this call started.
	subagentCalls []*toolCall
	// itemIndex is the main view's item showing the call, folded into the
	// subagent call that made it; agentItem the same for subagents' views.
	itemIndex int
	agentItem map[string]int
}

// status follows the call's task once the call returned: the task goes on.
func (call *toolCall) status() callStatus {
	if call.task != nil && call.finished != nil {
		switch call.task.Status {
		case domain.TaskRunning:
			return callRunning
		case domain.TaskFailed:
			return callFailed
		case domain.TaskStopped:
			return callInterrupted
		}
		return callDone
	}
	finished := call.finished
	switch {
	case finished == nil && call.stopped:
		return callInterrupted
	case finished == nil:
		return callRunning
	case finished.NotRun == domain.NotRunDenied:
		return callDenied
	case finished.NotRun == domain.NotRunInterrupted, finished.Command != nil && finished.Command.Interrupted:
		return callInterrupted
	case finished.IsError:
		return callFailed
	}
	return callDone
}

func (call *toolCall) taskRunning() bool {
	return call.task != nil && call.task.Running()
}

func (call *toolCall) kind() domain.ToolKind {
	return call.called.Action.Kind
}

func (call *toolCall) isSubagent() bool {
	return call.kind() == domain.ToolSubagent
}

// mcpCall is the server and tool of an MCP call.
func (call *toolCall) mcpCall() (domain.MCPCall, bool) {
	if call.kind() != domain.ToolMCP || call.called.Action.MCP == nil {
		return domain.MCPCall{}, false
	}
	return *call.called.Action.MCP, true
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

// toolGroup is a run of tool calls between two pieces of the agent's text.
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

// kindPhrase is how a group's summary counts a kind: "<verb> N <noun>".
// Calls of other tools are counted per name.
type kindPhrase struct {
	verb, singular, plural string
}

var kindPhrases = map[domain.ToolKind]kindPhrase{
	domain.ToolRead:      {"read", "file", "files"},
	domain.ToolEdit:      {"edited", "file", "files"},
	domain.ToolWrite:     {"wrote", "file", "files"},
	domain.ToolCommand:   {"ran", "command", "commands"},
	domain.ToolSearch:    {"searched", "pattern", "patterns"},
	domain.ToolFetch:     {"fetched", "page", "pages"},
	domain.ToolWebSearch: {"ran", "web search", "web searches"},
	domain.ToolSubagent:  {"ran", "subagent", "subagents"},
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
		key := tallyKey(call)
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

func tallyKey(call *toolCall) string {
	if mcp, isMCP := call.mcpCall(); isMCP {
		return "mcp:" + mcp.Server
	}
	if _, known := kindPhrases[call.kind()]; known {
		return "kind:" + string(call.kind())
	}
	return "tool:" + call.called.Name
}

func tallyPhrase(counted *tally, nounsUsed map[string]bool) string {
	count := len(counted.calls)
	first := counted.calls[0]
	if mcp, isMCP := first.mcpCall(); isMCP {
		return fmt.Sprintf("%d %s to %s", count, plural(count, "call", "calls"), mcp.Server)
	}
	phrase, known := kindPhrases[first.kind()]
	if !known {
		if count == 1 {
			return "used " + first.called.Name
		}
		return fmt.Sprintf("used %s %d times", first.called.Name, count)
	}
	text := fmt.Sprintf("%s %d", phrase.verb, count)
	// "Read 2 files, edited 1": a noun said once covers what follows.
	if !nounsUsed[phrase.singular] {
		text += " " + plural(count, phrase.singular, phrase.plural)
		nounsUsed[phrase.singular] = true
	}
	if first.isSubagent() {
		text += subagentDetail(counted.calls)
	}
	return text
}

// subagentDetail names the subagent types and, while some run, how many
// calls those made so far.
func subagentDetail(calls []*toolCall) string {
	var details []string
	runningCalls := 0
	anyRunning := false
	for _, call := range calls {
		if subagentType := call.subagentCall().AgentType; subagentType != "" && !slices.Contains(details, subagentType) {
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

// subagentCall is the subagent call's input; empty when the agent gave none.
func (call *toolCall) subagentCall() domain.SubagentCall {
	if call.called.Action.Subagent == nil {
		return domain.SubagentCall{}
	}
	return *call.called.Action.Subagent
}

func plural(count int, singular, pluralForm string) string {
	if count == 1 {
		return singular
	}
	return pluralForm
}
