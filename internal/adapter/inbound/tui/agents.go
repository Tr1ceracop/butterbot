package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// mainAgentHandle names the main agent in :agent.
const mainAgentHandle = "main"

// agentFilter decides which agents the agents tab lists: the active (running)
// ones and the one shown, or all with showAll. hidden holds, by agent, the
// run an inactive agent was removed in with x; running again lists it again.
type agentFilter struct {
	showAll bool
	hidden  map[string]string
}

// agentRow is a line of the agents tab; call is nil for the main agent.
type agentRow struct {
	agentID string
	handle  string
	call    *toolCall
	depth   int
}

func (transcript *transcript) agentCall(agentID string) *toolCall {
	call := transcript.calls[agentID]
	if call == nil || !call.isSubagent() {
		return nil
	}
	return call
}

// parentAgent is the agent that started a subagent, "" for the main one.
func (transcript *transcript) parentAgent(agentID string) string {
	if call := transcript.agentCall(agentID); call != nil {
		return call.called.ParentToolUseID
	}
	return ""
}

// childAgents are the subagents an agent started, in order.
func (transcript *transcript) childAgents(agentID string) []*toolCall {
	var children []*toolCall
	for _, childID := range transcript.agentOrder {
		if call := transcript.agentCall(childID); call != nil && call.called.ParentToolUseID == agentID {
			children = append(children, call)
		}
	}
	return children
}

func (call *toolCall) background() bool {
	return call.subagentCall().Background || call.task != nil
}

// agentName is how lists and headers name a subagent: its type and task.
func agentName(call *toolCall) string {
	subagent := call.subagentCall()
	name := joinNonEmpty(": ", subagent.AgentType, subagent.Description)
	if name == "" {
		return "subagent"
	}
	return name
}

var nonHandleRunes = regexp.MustCompile(`[^a-z0-9]+`)

// agentHandles names each subagent for :agent, by id: its task in lower
// case words joined by "-", or its type, numbered where names repeat.
func (transcript *transcript) agentHandles() map[string]string {
	handles := map[string]string{}
	used := map[string]bool{mainAgentHandle: true}
	for _, agentID := range transcript.agentOrder {
		call := transcript.agentCall(agentID)
		if call == nil {
			continue
		}
		subagent := call.subagentCall()
		base := strings.Trim(nonHandleRunes.ReplaceAllString(strings.ToLower(subagent.Description), "-"), "-")
		if base == "" {
			base = strings.Trim(nonHandleRunes.ReplaceAllString(strings.ToLower(subagent.AgentType), "-"), "-")
		}
		if base == "" {
			base = "agent"
		}
		if len(base) > 24 {
			base = strings.TrimRight(base[:24], "-")
		}
		handle := base
		for number := 2; used[handle]; number++ {
			handle = fmt.Sprintf("%s-%d", base, number)
		}
		used[handle] = true
		handles[agentID] = handle
	}
	return handles
}

// agentRows lists the main agent, then every subagent below the one that
// started it.
func (transcript *transcript) agentRows() []agentRow {
	handles := transcript.agentHandles()
	rows := []agentRow{{handle: mainAgentHandle}}
	var walk func(agentID string, depth int)
	walk = func(agentID string, depth int) {
		for _, child := range transcript.childAgents(agentID) {
			rows = append(rows, agentRow{agentID: child.called.ID, handle: handles[child.called.ID], call: child, depth: depth})
			walk(child.called.ID, depth+1)
		}
	}
	walk("", 1)
	return rows
}

// agentByHandle finds the agent :agent names; false for none.
func (transcript *transcript) agentByHandle(handle string) (string, bool) {
	if handle == mainAgentHandle {
		return "", true
	}
	for agentID, known := range transcript.agentHandles() {
		if known == handle {
			return agentID, true
		}
	}
	return "", false
}

func (transcript *transcript) runningAgents() int {
	running := 0
	for _, agentID := range transcript.agentOrder {
		if call := transcript.agentCall(agentID); call != nil && call.subagentRunning() {
			running++
		}
	}
	return running
}

// listedAgents are the rows the agents tab shows. An agent that is listed keeps
// the agents above it listed, so it stays in its place in the tree.
func (chatModel model) listedAgents() []agentRow {
	rows := chatModel.transcript.agentRows()
	listed := map[string]bool{"": true}
	for _, row := range rows {
		if row.call == nil || !chatModel.agentListed(row) {
			continue
		}
		for agentID := row.agentID; agentID != "" && !listed[agentID]; agentID = chatModel.transcript.parentAgent(agentID) {
			listed[agentID] = true
		}
	}
	return slices.DeleteFunc(rows, func(row agentRow) bool { return !listed[row.agentID] })
}

func (chatModel model) agentListed(row agentRow) bool {
	if row.call.subagentRunning() || row.agentID == chatModel.agent {
		return true
	}
	if hiddenRun, hidden := chatModel.agentFilter.hidden[row.agentID]; hidden && hiddenRun == runOf(row.call) {
		return false
	}
	return chatModel.agentFilter.showAll
}

// hiddenCount is how many agents the list leaves out.
func (chatModel model) hiddenCount() int {
	return len(chatModel.transcript.agentRows()) - len(chatModel.listedAgents())
}

// hideAgent takes an inactive agent off the list until it runs again.
func (chatModel *model) hideAgent(row agentRow) bool {
	switch {
	case row.call == nil:
		chatModel.notice = "the main agent stays"
		return false
	case row.call.subagentRunning():
		chatModel.notice = "the agent is still active"
		return false
	}
	if chatModel.agentFilter.hidden == nil {
		chatModel.agentFilter.hidden = map[string]string{}
	}
	chatModel.agentFilter.hidden[row.agentID] = runOf(row.call)
	return true
}

func runOf(call *toolCall) string {
	if call.task != nil {
		return call.task.RunID
	}
	return ""
}

// openAgentsTab opens the pane on the agents tab; false without subagents.
func (chatModel *model) openAgentsTab() bool {
	if !chatModel.transcript.hasSubagents() {
		return false
	}
	chatModel.openPane(agentsTab)
	return true
}

func (transcript *transcript) hasSubagents() bool {
	return len(transcript.agentRows()) > 1
}

// shownAgentIndex is the row of the agent shown, which the agents tab
// highlights.
func (chatModel model) shownAgentIndex(rows []agentRow) int {
	return max(slices.IndexFunc(rows, func(row agentRow) bool { return row.agentID == chatModel.agent }), 0)
}

// handleAgentsTabKey moves the highlight, and with it the agent shown.
func (chatModel *model) handleAgentsTabKey(keystroke string) bool {
	rows := chatModel.listedAgents()
	selected := chatModel.shownAgentIndex(rows)
	switch keystroke {
	case "j", "down":
		chatModel.openAgent(rows[min(selected+1, len(rows)-1)].agentID)
	case "k", "up":
		chatModel.openAgent(rows[max(selected-1, 0)].agentID)
	case "g", "home":
		chatModel.openAgent(rows[0].agentID)
	case "G", "end":
		chatModel.openAgent(rows[len(rows)-1].agentID)
	case "enter", "esc":
		chatModel.pane.open, chatModel.pane.focused = false, false
	case "x":
		row := rows[selected]
		if chatModel.hideAgent(row) {
			chatModel.openAgent(chatModel.transcript.parentAgent(row.agentID))
		}
	case "a":
		chatModel.agentFilter.showAll = !chatModel.agentFilter.showAll
	default:
		return false
	}
	return true
}

// stepAgent moves the agents tab's highlight by delta rows.
func (chatModel *model) stepAgent(delta int) {
	rows := chatModel.listedAgents()
	selected := chatModel.shownAgentIndex(rows)
	chatModel.openAgent(rows[max(min(selected+delta, len(rows)-1), 0)].agentID)
}

// agentsSummary is the agents tab's label in the tab bar.
func (chatModel model) agentsSummary() string {
	filter := "active"
	if chatModel.agentFilter.showAll {
		filter = "all"
	}
	summary := fmt.Sprintf("%s · %d running", filter, chatModel.transcript.runningAgents())
	if hidden := chatModel.hiddenCount(); hidden > 0 {
		summary += fmt.Sprintf(" · %d inactive not shown", hidden)
	}
	return summary
}

// agentsListOffset is the first row the agents tab shows in height lines.
func agentsListOffset(selected, height int) int {
	return max(selected-height+1, 0)
}

// agentsTabLines is the agents tab below its tab bar.
func (chatModel model) agentsTabLines(width, height int) []string {
	rows := chatModel.listedAgents()
	if !chatModel.transcript.hasSubagents() {
		return fitBlock([]string{dimStyle.Render("No subagents.")}, width, height)
	}
	selected := chatModel.shownAgentIndex(rows)
	var lines []string
	for index := agentsListOffset(selected, height); index < len(rows) && len(lines) < height; index++ {
		lines = append(lines, chatModel.agentRowLine(rows[index], width, index == selected))
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) agentRowLine(row agentRow, width int, selected bool) string {
	indent := strings.Repeat("  ", row.depth)
	// Deeper rows give their indent back from the handle, so names align.
	handleWidth := max(24-len(indent), len(row.handle))
	icon, name, facts := "●", "main agent", ""
	if row.call != nil {
		icon = ansiStrip(statusIcon(row.call))
		name = agentName(row.call)
		parts := []string{statusWord(row.call)}
		if runtime := agentRuntime(row.call); runtime > 0 {
			parts = append(parts, shortDuration(runtime))
		}
		count := agentToolCount(row.call)
		parts = append(parts, fmt.Sprintf("%d %s", count, plural(count, "call", "calls")))
		facts = strings.Join(parts, " · ")
	}
	if usage, known := chatModel.contexts[row.agentID]; known {
		facts = joinNonEmpty(" · ", facts, contextLabel(usage))
	}
	marker := "  "
	if row.agentID == chatModel.agent {
		marker = "▸ "
	}
	handle := fmt.Sprintf("%-*s", handleWidth, row.handle)
	room := width - lipgloss.Width(facts) - 1
	label := truncate(marker+indent+icon+" "+handle+" "+name, max(room, 8))
	gap := max(width-lipgloss.Width(label)-lipgloss.Width(facts), 1)
	line := label + strings.Repeat(" ", gap) + facts
	if selected {
		return selectedStyle.Render(fitLine(line, width))
	}
	if row.call != nil && !row.call.subagentRunning() {
		return dimStyle.Render(line)
	}
	return line
}

// clickAgentRow opens the clicked agent of the agents tab.
func (chatModel *model) clickAgentRow(listRow int) {
	rows := chatModel.listedAgents()
	offset := agentsListOffset(chatModel.shownAgentIndex(rows), max(chatModel.bodyHeight()-1, 1))
	if index := offset + listRow; index < len(rows) {
		chatModel.openAgent(rows[index].agentID)
	}
}

// openAgent switches the window to an agent's view; the main view keeps
// its scroll position, and a subagent's starts at its newest lines.
func (chatModel *model) openAgent(agentID string) {
	if agentID == chatModel.agent {
		return
	}
	if chatModel.agentOffsets == nil {
		chatModel.agentOffsets = map[string]int{}
	}
	chatModel.agentOffsets[chatModel.agent] = chatModel.viewport.YOffset()
	chatModel.agent = agentID
	if agentID != "" {
		chatModel.inserting, chatModel.scrolling = false, false
	}
	chatModel.pane.selectedID, chatModel.pane.listOffset = "", 0
	chatModel.pane.fullscreen = false
	chatModel.endSelection()
	chatModel.diffPane.selectedRepo, chatModel.diffPane.selectedPath, chatModel.diffPane.selectedIndex = "", "", 0
	chatModel.diffPane.linesFocused, chatModel.diffPane.listOffset = false, 0
	chatModel.layout(false)
	if offset, known := chatModel.agentOffsets[agentID]; known {
		chatModel.viewport.SetYOffset(offset)
	} else {
		chatModel.viewport.GotoBottom()
	}
}

// backToParent opens the agent that started the open one; back on the
// main view, it shows the call the subagent ran from.
func (chatModel *model) backToParent() {
	if chatModel.agent == "" {
		return
	}
	call := chatModel.transcript.agentCall(chatModel.agent)
	parentID := chatModel.transcript.parentAgent(chatModel.agent)
	chatModel.openAgent(parentID)
	if call != nil {
		chatModel.scrollToItem(call.itemIn(parentID))
	}
}

func (chatModel *model) scrollToItem(itemIndex int) {
	if itemIndex < 0 || itemIndex+1 >= len(chatModel.itemStarts) {
		return
	}
	chatModel.viewport.SetYOffset(max(chatModel.itemStarts[itemIndex]-1, 0))
}

// turnOf is the turn a call ran in, counted in the main view.
func (transcript *transcript) turnOf(call *toolCall) int {
	turn := 1
	for index := 0; index < call.itemIndex && index < len(transcript.items); index++ {
		if transcript.items[index].kind == turnItem {
			turn = transcript.items[index].turn.Index + 1
		}
	}
	return turn
}

// agentRuntime is how long the agent ran, or runs so far.
func agentRuntime(call *toolCall) time.Duration {
	if duration := callDuration(call); duration > 0 && !call.subagentRunning() {
		return duration
	}
	if call.subagentRunning() && !call.called.At.IsZero() {
		return time.Since(call.called.At)
	}
	return 0
}

func agentToolCount(call *toolCall) int {
	if call.finished != nil && call.finished.Subagent != nil && call.finished.Subagent.ToolUseCount > len(call.subagentCalls) {
		return call.finished.Subagent.ToolUseCount
	}
	return len(call.subagentCalls)
}

// agentReport is a finished subagent's report: from its call's result, or
// for a background one from its task.
func agentReport(call *toolCall) string {
	if call.subagentRunning() {
		return ""
	}
	if call.task != nil && call.task.Report != "" {
		return call.task.Report
	}
	if call.finished != nil && call.finished.Subagent != nil {
		return call.finished.Subagent.Report
	}
	return ""
}

func (transcript *transcript) headerState(call *toolCall, spinnerFrame string) string {
	state := fmt.Sprintf("%s|%s|%d|%d|%d|%s", statusWord(call), agentRuntime(call).Round(time.Second), agentToolCount(call), len(agentReport(call)), transcript.turnOf(call), transcript.worktreeFact(call))
	if call.subagentRunning() {
		state += "|" + spinnerFrame
	}
	return state
}

// worktreeRemoved tells that a subagent with a worktree of its own
// finished without changes, so the agent removed the worktree.
func worktreeRemoved(call *toolCall) bool {
	run := call.finished
	return call.subagentCall().OwnWorktree && run != nil && run.Subagent != nil && run.Subagent.Status == "completed" && run.Subagent.Worktree == nil
}

// worktreeFact tells where a subagent with a worktree of its own works.
func (transcript *transcript) worktreeFact(call *toolCall) string {
	if !call.subagentCall().OwnWorktree {
		return ""
	}
	if worktreeRemoved(call) {
		return "own worktree · removed, no changes"
	}
	if worktree, known := transcript.worktrees.Of(call.called.ID); known {
		return "own worktree · branch " + worktree.Branch
	}
	return "own worktree"
}

func (transcript *transcript) renderAgentHeader(call *toolCall, width int, spinnerFrame string) string {
	innerWidth := max(width-4, 16)
	icon := statusIcon(call)
	if call.subagentRunning() {
		icon = toolStyle.Render(spinnerFrame)
	}
	facts := []string{icon + " " + statusWord(call)}
	if runtime := agentRuntime(call); runtime > 0 {
		facts = append(facts, shortDuration(runtime))
	}
	count := agentToolCount(call)
	facts = append(facts, fmt.Sprintf("%d tool %s", count, plural(count, "call", "calls")))
	if call.background() {
		facts = append(facts, "background")
	}
	facts = append(facts, fmt.Sprintf("ran in turn %d", transcript.turnOf(call)))
	lines := []string{cardTitleStyle.Render(truncate(agentName(call), innerWidth)), dimStyle.Render(strings.Join(facts, dimStyle.Render(" · ")))}
	if fact := transcript.worktreeFact(call); fact != "" {
		lines = append(lines, toolStyle.Render(truncate(fact, innerWidth)))
	}
	if report := strings.TrimSpace(agentReport(call)); report != "" {
		lines = append(lines, "", renderMarkdown(report, innerWidth))
	}
	return cardStyle.Width(width).Render(strings.Join(lines, "\n"))
}

// agentFilesChanged reports whether a call of the agent's may have changed
// files: an edit, a write or a command.
func agentFilesChanged(call *toolCall) bool {
	switch call.kind() {
	case domain.ToolEdit, domain.ToolWrite, domain.ToolCommand:
		return true
	}
	return false
}
