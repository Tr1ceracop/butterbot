package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// detailLines renders the call for the Tools tab's lower half, per kind.
func (chatModel model) detailLines(call *toolCall, width int) []string {
	width = max(width, 10)
	lines := []string{detailTitle(call)}
	switch call.kind() {
	case domain.ToolCommand:
		lines = append(lines, chatModel.commandDetail(call, width)...)
	case domain.ToolEdit, domain.ToolWrite:
		if hasChange(call) {
			lines = append(lines, chatModel.fileChangeDetail(call, width)...)
		} else {
			lines = append(lines, genericDetail(call, width)...)
		}
	case domain.ToolRead:
		lines = append(lines, readDetail(call, chatModel.transcript.rootDir, width)...)
	case domain.ToolSearch:
		lines = append(lines, searchDetail(call, chatModel.transcript.rootDir, width)...)
	case domain.ToolSubagent:
		lines = append(lines, chatModel.subagentDetail(call, width)...)
	default:
		lines = append(lines, genericDetail(call, width)...)
	}
	if call.finished != nil && call.finished.Truncated {
		lines = append(lines, dimStyle.Render("… cut at 64 KB"))
	}
	return lines
}

func detailTitle(call *toolCall) string {
	title := call.called.Name
	if mcp, isMCP := call.mcpCall(); isMCP {
		title = mcp.Server + " · " + callName(call)
	}
	parts := []string{statusIcon(call) + " " + lipgloss.NewStyle().Bold(true).Render(title), statusWord(call)}
	if duration := callDuration(call); duration > 0 {
		parts = append(parts, shortDuration(duration))
	}
	return strings.Join(parts, dimStyle.Render(" · "))
}

func sectionRule(label string, width int) string {
	text := "── " + label + " "
	return dimStyle.Render(text + strings.Repeat("─", max(width-lipgloss.Width(text), 0)))
}

// commandCall is the command call's input; empty when the agent gave none.
func (call *toolCall) commandCall() domain.CommandCall {
	if call.called.Action.Command == nil {
		return domain.CommandCall{}
	}
	return *call.called.Action.Command
}

// outcomeLines tells why a call has no regular result: it was denied,
// interrupted, cut off by its turn's end, failed, or still runs.
func outcomeLines(call *toolCall, width int) ([]string, bool) {
	switch call.status() {
	case callRunning:
		return []string{dimStyle.Render("running…")}, true
	case callDenied:
		return append([]string{warningStyle.Render("⊘ denied")}, styledBlock(call.finished.Output, width, dimStyle)...), true
	case callInterrupted:
		if call.task != nil && call.finished != nil {
			return []string{warningStyle.Render("■ stopped"), dimStyle.Render("the background task was stopped")}, true
		}
		if call.finished == nil {
			return []string{warningStyle.Render("■ interrupted"), dimStyle.Render("no result: the turn ended or the agent stopped")}, true
		}
		if call.finished.NotRun == domain.NotRunInterrupted {
			return append([]string{warningStyle.Render("■ interrupted")}, styledBlock(call.finished.Output, width, dimStyle)...), true
		}
	}
	return nil, false
}

func styledBlock(text string, width int, style lipgloss.Style) []string {
	lines := wrapText(plainText(text), width)
	for index, line := range lines {
		lines[index] = style.Render(line)
	}
	return lines
}

func (chatModel model) commandDetail(call *toolCall, width int) []string {
	var lines []string
	command := call.commandCall()
	for index, commandLine := range wrapText(plainText(command.Command), width-2) {
		prefix := "  "
		if index == 0 {
			prefix = toolStyle.Render("$ ")
		}
		lines = append(lines, prefix+commandLine)
	}
	if command.Description != "" {
		lines = append(lines, styledBlock(command.Description, width, dimStyle)...)
	}
	if command.WorkDir != "" {
		lines = append(lines, dimStyle.Render("cwd: "+relativePath(command.WorkDir, chatModel.transcript.rootDir)))
	}
	if outcome, done := outcomeLines(call, width); done {
		return append(lines, outcome...)
	}
	finished := call.finished
	output := finished.Command
	exitLabel := "exit 0"
	switch {
	case output != nil && output.Interrupted:
		exitLabel = "interrupted"
	case output != nil && output.ExitCode != 0:
		exitLabel = fmt.Sprintf("exit %d", output.ExitCode)
	case finished.IsError:
		exitLabel = "failed"
	}
	switch {
	case output != nil && (output.Stdout != "" || output.Stderr != ""):
		if output.Stdout != "" {
			lines = append(lines, sectionRule("stdout", width))
			lines = append(lines, wrapText(plainText(output.Stdout), width)...)
		}
		if output.Stderr != "" {
			lines = append(lines, sectionRule("stderr", width))
			lines = append(lines, styledBlock(output.Stderr, width, warningStyle)...)
		}
	case strings.TrimSpace(finished.Output) != "" && (output == nil || finished.IsError):
		// A failed command's streams may come merged into the text.
		lines = append(lines, sectionRule("output", width))
		lines = append(lines, wrapText(plainText(finished.Output), width)...)
	default:
		lines = append(lines, dimStyle.Render("(no output)"))
	}
	succeeded := exitLabel == "exit 0"
	if duration := finished.Duration(); duration > 0 {
		exitLabel += " · " + shortDuration(duration)
	}
	rule := sectionRule(exitLabel, width)
	if !succeeded {
		rule = errorStyle.Render(ansiStrip(rule))
	}
	return append(lines, rule)
}

func (chatModel model) fileChangeDetail(call *toolCall, width int) []string {
	header := relativePath(call.called.Action.Path, chatModel.transcript.rootDir)
	if added, removed, known := lineCounts(call); known {
		header += "  " + addedStyle.Render(fmt.Sprintf("+%d", added)) + " " + removedStyle.Render(fmt.Sprintf("−%d", removed))
	}
	lines := []string{header}
	outcome, notDone := outcomeLines(call, width)
	if notDone {
		lines = append(lines, outcome...)
	}
	if call.status() == callFailed {
		lines = append(lines, sectionRule("error", width))
		return append(lines, styledBlock(call.finished.Output, width, errorStyle)...)
	}
	return append(lines, changeLines(call, chatModel.changes[call.called.ID], chatModel.transcript.rootDir, width)...)
}

func readDetail(call *toolCall, rootDir string, width int) []string {
	lines := []string{relativePath(call.called.Action.Path, rootDir)}
	lineRange := domain.LineRange{}
	if call.called.Action.Lines != nil {
		lineRange = *call.called.Action.Lines
	}
	switch {
	case lineRange.Offset > 0 && lineRange.Limit > 0:
		lines = append(lines, fmt.Sprintf("lines %d–%d", lineRange.Offset, lineRange.Offset+lineRange.Limit-1))
	case lineRange.Offset > 0:
		lines = append(lines, fmt.Sprintf("from line %d", lineRange.Offset))
	case lineRange.Limit > 0:
		lines = append(lines, fmt.Sprintf("first %d lines", lineRange.Limit))
	default:
		lines = append(lines, "whole file")
	}
	if outcome, done := outcomeLines(call, width); done {
		return append(lines, outcome...)
	}
	if call.status() == callFailed {
		return append(lines, styledBlock(call.finished.Output, width, errorStyle)...)
	}
	count := len(splitLines(call.finished.Output))
	return append(lines, dimStyle.Render(fmt.Sprintf("%d %s read · content collapsed", count, plural(count, "line", "lines"))))
}

func searchDetail(call *toolCall, rootDir string, width int) []string {
	search := domain.SearchCall{}
	if call.called.Action.Search != nil {
		search = *call.called.Action.Search
	}
	lines := []string{"pattern: " + search.Pattern}
	path := call.called.Action.Path
	if path == "" {
		path = "."
	}
	lines = append(lines, "path: "+relativePath(path, rootDir))
	for _, key := range slices.Sorted(maps.Keys(search.Filters)) {
		lines = append(lines, key+": "+search.Filters[key])
	}
	if outcome, done := outcomeLines(call, width); done {
		return append(lines, outcome...)
	}
	if call.status() == callFailed {
		return append(lines, styledBlock(call.finished.Output, width, errorStyle)...)
	}
	return append(lines, dimStyle.Render(matchCount(call.finished.Output)+" · matches collapsed"))
}

// matchCount takes the tool's own count ("Found 3 files") when it gives one.
func matchCount(output string) string {
	first := firstLine(output)
	switch {
	case strings.HasPrefix(first, "Found "), strings.HasPrefix(first, "No "):
		return strings.TrimSuffix(first, " …")
	}
	count := len(splitLines(output))
	return fmt.Sprintf("%d %s", count, plural(count, "match", "matches"))
}

func (chatModel model) subagentDetail(call *toolCall, width int) []string {
	run := (*domain.SubagentRun)(nil)
	if call.finished != nil {
		run = call.finished.Subagent
	}
	subagent := call.subagentCall()
	agentType := subagent.AgentType
	if run != nil && run.AgentType != "" {
		agentType = run.AgentType
	}
	facts := []string{agentType}
	if count := len(call.subagentCalls); count > 0 {
		facts = append(facts, fmt.Sprintf("%d %s", count, plural(count, "call", "calls")))
	}
	if subagent.Background {
		facts = append(facts, "background")
	}
	lines := []string{joinNonEmpty(" · ", facts...)}
	if subagent.Description != "" {
		lines = append(lines, styledBlock(subagent.Description, width, lipgloss.NewStyle().Bold(true))...)
	}
	if subagent.Prompt != "" {
		lines = append(lines, sectionRule("prompt", width))
		lines = append(lines, wrapText(plainText(subagent.Prompt), width)...)
	}
	if len(call.subagentCalls) > 0 {
		lines = append(lines, sectionRule("calls", width))
		for _, subagentCall := range call.subagentCalls {
			row := toolRow{call: subagentCall}
			lines = append(lines, renderToolRow(row, chatModel.transcript.rootDir, width, false, false))
		}
	}
	if outcome, done := outcomeLines(call, width); done {
		return append(lines, outcome...)
	}
	if call.status() == callFailed {
		lines = append(lines, sectionRule("error", width))
		return append(lines, styledBlock(call.finished.Output, width, errorStyle)...)
	}
	report := call.finished.Output
	if run != nil {
		report = run.Report
	}
	if call.task != nil && call.task.Report != "" {
		report = call.task.Report
	}
	if strings.TrimSpace(report) == "" {
		return lines
	}
	lines = append(lines, sectionRule("report", width))
	return append(lines, strings.Split(chatModel.cachedMarkdown(call.called.ID, report, width), "\n")...)
}

// cachedMarkdown keeps a report's rendering per width: glamour is too slow
// on every redraw.
func (chatModel model) cachedMarkdown(callID, text string, width int) string {
	key := fmt.Sprintf("%s@%d@%d", callID, width, len(text))
	if rendered, cached := chatModel.markdown[key]; cached {
		return rendered
	}
	rendered := renderMarkdown(text, width)
	chatModel.markdown[key] = rendered
	return rendered
}

// genericDetail covers MCP and every other tool: arguments as indented
// key/values, then the result.
func genericDetail(call *toolCall, width int) []string {
	var lines []string
	if len(call.called.Input) > 0 {
		lines = append(lines, sectionRule("arguments", width))
		lines = append(lines, keyValueLines(call.called.Input, 0, width)...)
	}
	if outcome, done := outcomeLines(call, width); done {
		return append(lines, outcome...)
	}
	if call.status() == callFailed {
		lines = append(lines, sectionRule("error", width))
		return append(lines, styledBlock(call.finished.Output, width, errorStyle)...)
	}
	lines = append(lines, sectionRule("result", width))
	if strings.TrimSpace(call.finished.Output) == "" {
		return append(lines, dimStyle.Render("(empty)"))
	}
	return append(lines, wrapText(plainText(call.finished.Output), width)...)
}

func keyValueLines(values map[string]any, depth int, width int) []string {
	indent := strings.Repeat("  ", depth)
	var lines []string
	for _, key := range slices.Sorted(maps.Keys(values)) {
		lines = append(lines, valueLines(indent+key+": ", values[key], depth, width)...)
	}
	return lines
}

func valueLines(label string, value any, depth int, width int) []string {
	keyLabel := dimStyle.Render(label)
	blockLabel := dimStyle.Render(strings.TrimRight(label, " "))
	switch typed := value.(type) {
	case map[string]any:
		return append([]string{blockLabel}, keyValueLines(typed, depth+1, width)...)
	case []any:
		lines := []string{blockLabel}
		itemIndent := strings.Repeat("  ", depth+1) + "- "
		for _, element := range typed {
			lines = append(lines, valueLines(itemIndent, element, depth+1, width)...)
		}
		return lines
	case string:
		textLines := wrapText(plainText(typed), max(width-lipgloss.Width(label), 10))
		if len(textLines) == 0 {
			return []string{keyLabel + `""`}
		}
		lines := []string{keyLabel + textLines[0]}
		continuation := strings.Repeat(" ", lipgloss.Width(label))
		for _, textLine := range textLines[1:] {
			lines = append(lines, continuation+textLine)
		}
		return lines
	}
	return []string{keyLabel + fmt.Sprint(value)}
}
