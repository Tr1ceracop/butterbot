package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var (
	doneStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	subagentStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
)

// toolRow is a line of the Tools tab's list: a turn header when call is
// nil, else a call, indented by depth when a subagent made it.
type toolRow struct {
	turn  int
	call  *toolCall
	depth int
	// agentName names the subagent of a call mixed into the main agent's list.
	agentName string
}

// toolRows are the Tools tab's rows for the shown view and the tab's toggles.
func (chatModel model) toolRows() []toolRow {
	var rows []toolRow
	if chatModel.agent == "" && chatModel.pane.subagentCalls {
		rows = chatModel.mixedToolRows()
	} else {
		rows = chatModel.transcript.toolRows(chatModel.agent, chatModel.pane.expanded)
	}
	if !chatModel.pane.changedOnly {
		return rows
	}
	return keepRows(rows, func(call *toolCall) bool { return chatModel.calls.changedFiles(call.called.ID) })
}

// mixedToolRows lists every call, subagents' included, by the turn and in
// the order they started.
func (chatModel model) mixedToolRows() []toolRow {
	var rows []toolRow
	shownTurn := 0
	for _, toolUseID := range chatModel.calls.order {
		call, known := chatModel.transcript.calls[toolUseID]
		if !known {
			continue
		}
		turn := chatModel.calls.turn[toolUseID]
		if turn != shownTurn {
			rows = append(rows, toolRow{turn: turn})
			shownTurn = turn
		}
		row := toolRow{turn: turn, call: call}
		if parent := chatModel.transcript.agentCall(call.called.ParentToolUseID); parent != nil {
			row.agentName = agentName(parent)
		}
		rows = append(rows, row)
	}
	return rows
}

// keepRows keeps the calls that pass, and the turn headers above them.
func keepRows(rows []toolRow, keep func(*toolCall) bool) []toolRow {
	var kept []toolRow
	var header *toolRow
	for index, row := range rows {
		switch {
		case row.call == nil:
			header = &rows[index]
		case keep(row.call):
			if header != nil {
				kept = append(kept, *header)
				header = nil
			}
			kept = append(kept, row)
		}
	}
	return kept
}

// toolRows lists every call of an agent's view under the turn it belongs
// to; calls after the last recorded turn belong to the next one. A
// subagent's view has no turns, so no turn headers. A subagent's calls
// follow its row while it is expanded.
func (transcript *transcript) toolRows(agentID string, expanded map[string]bool) []toolRow {
	var rows []toolRow
	var pending []*toolCall
	flush := func(turn int) {
		if len(pending) == 0 {
			return
		}
		if agentID == "" {
			rows = append(rows, toolRow{turn: turn})
		}
		for _, call := range pending {
			rows = append(rows, toolRow{turn: turn, call: call})
			if expanded[call.called.ID] {
				for _, subagentCall := range call.subagentCalls {
					rows = append(rows, toolRow{turn: turn, call: subagentCall, depth: 1})
				}
			}
		}
		pending = nil
	}
	lastTurn := 0
	for _, item := range transcript.viewItems(agentID) {
		switch item.kind {
		case groupItem:
			pending = append(pending, item.group.calls...)
		case turnItem:
			flush(item.turn.Index)
			lastTurn = item.turn.Index
		}
	}
	flush(lastTurn + 1)
	return rows
}

// newestRow is the last top-level call's row, which the list follows.
func newestRow(rows []toolRow) int {
	for index := len(rows) - 1; index >= 0; index-- {
		if rows[index].call != nil && rows[index].depth == 0 {
			return index
		}
	}
	return -1
}

// rowOf finds the call's row; a call hidden in a collapsed subagent maps
// to the subagent's row.
func rowOf(rows []toolRow, call *toolCall, parentID string) int {
	if index := slices.IndexFunc(rows, func(row toolRow) bool { return row.call == call }); index >= 0 {
		return index
	}
	return slices.IndexFunc(rows, func(row toolRow) bool { return row.call != nil && row.call.called.ID == parentID })
}

// stepRow moves from a call row by delta call rows, staying in the list.
func stepRow(rows []toolRow, from, delta int) int {
	target := from
	for index := from + delta; index >= 0 && index < len(rows); index += delta {
		if rows[index].call != nil {
			target = index
			break
		}
	}
	return target
}

func renderToolRow(row toolRow, rootDir string, width int, selected, expanded bool) string {
	if row.call == nil {
		return dimStyle.Render(truncate(fmt.Sprintf("turn %d", row.turn), width))
	}
	call := row.call
	indent := strings.Repeat("  ", row.depth+1)
	if call.isSubagent() && len(call.subagentCalls) > 0 {
		fold := "▸ "
		if expanded {
			fold = "▾ "
		}
		indent = strings.Repeat("  ", row.depth) + fold
	}
	icon := statusIcon(call)
	name := callName(call)
	stat := callStat(call)
	agent := ""
	if row.agentName != "" {
		agent = truncate(row.agentName, max(width/4, 8))
		stat = joinNonEmpty(" · ", agent, stat)
	}
	room := width - lipgloss.Width(indent) - 2 - lipgloss.Width(stat) - 1
	label := fmt.Sprintf("%-6s %s", name, callArgument(call, rootDir))
	label = truncate(label, max(room, 4))
	gap := max(width-lipgloss.Width(indent)-2-lipgloss.Width(label)-lipgloss.Width(stat), 1)
	if selected {
		plainIcon := ansiStrip(icon)
		return selectedStyle.Render(indent+plainIcon+" "+label+strings.Repeat(" ", gap)) + styleStat(stat, selectedStyle, true)
	}
	if agent != "" {
		rest := strings.TrimPrefix(strings.TrimPrefix(stat, agent), " · ")
		styledStat := subagentStyle.Render(agent)
		if rest != "" {
			styledStat += styleStat(" · "+rest, dimStyle, false)
		}
		return indent + icon + " " + subagentStyle.Render(label) + strings.Repeat(" ", gap) + styledStat
	}
	return indent + icon + " " + label + strings.Repeat(" ", gap) + styleStat(stat, dimStyle, false)
}

// styleStat colours a stat's line counts, +n added and −n removed, and
// the rest of it with base.
func styleStat(stat string, base lipgloss.Style, selected bool) string {
	var styled strings.Builder
	for index, word := range strings.Split(stat, " ") {
		if index > 0 {
			styled.WriteString(base.Render(" "))
		}
		style := base
		switch {
		case len(word) > 1 && strings.HasPrefix(word, "+"):
			style = addedStyle.Reverse(selected)
		case len(word) > len("−") && strings.HasPrefix(word, "−"):
			style = removedStyle.Reverse(selected)
		}
		styled.WriteString(style.Render(word))
	}
	return styled.String()
}

func statusIcon(call *toolCall) string {
	status := call.status()
	if call.isSubagent() && call.subagentRunning() {
		status = callRunning
	}
	switch status {
	case callRunning:
		return toolStyle.Render("◌")
	case callFailed:
		return errorStyle.Render("✗")
	case callDenied:
		return warningStyle.Render("⊘")
	case callInterrupted:
		return warningStyle.Render("■")
	}
	return doneStyle.Render("✓")
}

func statusWord(call *toolCall) string {
	if call.taskRunning() && call.finished != nil || call.isSubagent() && call.status() == callDone && call.subagentRunning() {
		return "running in the background"
	}
	if call.task != nil && call.task.Status == domain.TaskStopped {
		return "stopped"
	}
	switch call.status() {
	case callRunning:
		return "running"
	case callFailed:
		return "failed"
	case callDenied:
		return "denied"
	case callInterrupted:
		return "interrupted"
	}
	return "done"
}

// callName shortens MCP tools to the tool's own name.
func callName(call *toolCall) string {
	if mcp, isMCP := call.mcpCall(); isMCP && mcp.Tool != "" {
		return mcp.Tool
	}
	return call.called.Name
}

// callArgument is what the list shows of a call's input.
func callArgument(call *toolCall, rootDir string) string {
	action := call.called.Action
	switch {
	case action.Kind == domain.ToolCommand && action.Command != nil:
		if description := firstLine(action.Command.Description); description != "" {
			return description
		}
		return firstLine(action.Command.Command)
	case action.Kind == domain.ToolRead, action.Kind == domain.ToolEdit, action.Kind == domain.ToolWrite:
		return relativePath(action.Path, rootDir)
	case action.Kind == domain.ToolSearch && action.Search != nil:
		argument := action.Search.Pattern
		if action.Path != "" {
			argument += " in " + relativePath(action.Path, rootDir)
		}
		return argument
	case action.Web != nil:
		return joinNonEmpty(" ", action.Web.URL, action.Web.Query)
	case action.Kind == domain.ToolSubagent:
		subagent := call.subagentCall()
		return joinNonEmpty(" · ", subagent.AgentType, subagent.Description)
	}
	summary := inputSummary(call.called.Input)
	if mcp, isMCP := call.mcpCall(); isMCP {
		return joinNonEmpty(" · ", mcp.Server, summary)
	}
	return summary
}

// inputSummary prefers the input's description, else its first text field.
func inputSummary(input map[string]any) string {
	if description, isText := input["description"].(string); isText && strings.TrimSpace(description) != "" {
		return firstLine(description)
	}
	for _, key := range slices.Sorted(maps.Keys(input)) {
		if value, isText := input[key].(string); isText && value != "" {
			return firstLine(value)
		}
	}
	return ""
}

// callStat is the list's short figure: lines changed, calls of a
// subagent, or how long the call took.
func callStat(call *toolCall) string {
	var parts []string
	if added, removed, known := lineCounts(call); known {
		parts = append(parts, fmt.Sprintf("+%d −%d", added, removed))
	}
	if call.isSubagent() && len(call.subagentCalls) > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", len(call.subagentCalls), plural(len(call.subagentCalls), "call", "calls")))
	}
	if duration := callDuration(call); duration > 0 {
		parts = append(parts, shortDuration(duration))
	}
	return strings.Join(parts, " · ")
}

// lineCounts come from an edit's patch, else from the call's snapshots,
// e.g. for a command that changed files.
func lineCounts(call *toolCall) (int, int, bool) {
	switch {
	case call.finished == nil:
		return 0, 0, false
	case call.finished.Edit != nil:
		stats := domain.StatsOf([]domain.FileDiff{{Hunks: call.finished.Edit.Hunks}})
		return stats.LinesAdded, stats.LinesRemoved, true
	case call.finished.Stats != nil:
		return call.finished.Stats.LinesAdded, call.finished.Stats.LinesRemoved, true
	}
	return 0, 0, false
}

// callDuration prefers a subagent's own measure, which a background run
// only has once it ended.
func callDuration(call *toolCall) time.Duration {
	if call.finished == nil {
		return 0
	}
	if subagent := call.finished.Subagent; subagent != nil && subagent.Duration > 0 {
		return subagent.Duration
	}
	return call.finished.Duration()
}

func shortDuration(duration time.Duration) string {
	if duration < time.Minute {
		return fmt.Sprintf("%.1fs", duration.Seconds())
	}
	return duration.Round(time.Second).String()
}

func relativePath(path, rootDir string) string {
	if rootDir == "" {
		return path
	}
	if path == rootDir {
		return "."
	}
	if rest, inside := strings.CutPrefix(path, strings.TrimSuffix(rootDir, "/")+"/"); inside {
		return rest
	}
	return path
}

func firstLine(text string) string {
	line, rest, multiline := strings.Cut(strings.TrimSpace(text), "\n")
	if multiline && strings.TrimSpace(rest) != "" {
		return line + " …"
	}
	return line
}

func joinNonEmpty(separator string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), separator)
}
