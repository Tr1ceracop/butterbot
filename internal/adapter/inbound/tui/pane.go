package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// splitMinWidth is the narrowest terminal that shows chat and pane side by
// side; below it the pane covers the chat while it has focus.
const splitMinWidth = 140

type paneTab int

const (
	toolsTab paneTab = iota
	changesTab
	agentsTab
)

var tabLabels = map[paneTab]string{toolsTab: "Tools", changesTab: "Changes", agentsTab: "Agents"}

// visibleTabs are the pane's tabs in order; the agents tab only while
// there are subagents.
func (chatModel model) visibleTabs() []paneTab {
	tabs := []paneTab{toolsTab, changesTab}
	if chatModel.transcript.hasSubagents() {
		tabs = append(tabs, agentsTab)
	}
	return tabs
}

func (chatModel model) nextTab() paneTab {
	tabs := chatModel.visibleTabs()
	index := slices.Index(tabs, chatModel.pane.tab)
	return tabs[(index+1)%len(tabs)]
}

// nextTabHint names the tab tab switches to.
func (chatModel model) nextTabHint() string {
	return "tab " + strings.ToLower(tabLabels[chatModel.nextTab()])
}

// pane is the right pane's state. The Tools tab selects a call by id, so
// the selection survives new calls; an empty id follows the newest call.
type pane struct {
	open       bool
	focused    bool
	fullscreen bool
	tab        paneTab
	selectedID string
	// expanded holds the subagent calls whose own calls are listed.
	expanded map[string]bool
	// changedOnly lists only calls that changed files; subagentCalls mixes
	// the subagents' calls into the main agent's list.
	changedOnly   bool
	subagentCalls bool

	listOffset   int
	detailOffset int
	// detailFor is the call detailOffset scrolls; another call starts at the top.
	detailFor string
}

func (chatModel model) split() bool {
	return chatModel.pane.open && chatModel.width >= splitMinWidth
}

func (chatModel model) chatWidth() int {
	if chatModel.split() {
		return chatModel.splitLeftWidth(chatPaneSplit, chatModel.width, chatModel.width/2)
	}
	return chatModel.width
}

// chatContentWidth is the chat's width inside its margins.
func (chatModel model) chatContentWidth() int {
	return max(chatModel.chatWidth()-2*chatMargin, 1)
}

func (chatModel model) paneWidth() int {
	if chatModel.split() {
		return chatModel.width - chatModel.chatWidth() - 1
	}
	return chatModel.width
}

// headerHeight is the framed header, its line and the frame's borders,
// under a blank line.
const headerHeight = 4

// bodyHeight leaves out the header, the command line and the status bar.
func (chatModel model) bodyHeight() int {
	return max(chatModel.height-headerHeight-1-chatModel.commandLineHeight(), 1)
}

// paneHasKeys tells whether keys go to the pane: it has focus and is on screen.
func (chatModel model) paneHasKeys() bool {
	return chatModel.pane.open && chatModel.pane.focused
}

func (chatModel *model) openPane(tab paneTab) {
	chatModel.pane.open, chatModel.pane.focused, chatModel.pane.tab = true, true, tab
	chatModel.pane.fullscreen = false
	if tab == toolsTab {
		chatModel.pane.selectedID = ""
	}
}

// selection lists the Tools tab's rows and the selected one, -1 for none.
func (chatModel model) selection() ([]toolRow, int) {
	rows := chatModel.toolRows()
	if call, known := chatModel.transcript.calls[chatModel.pane.selectedID]; known {
		if index := rowOf(rows, call, call.called.ParentToolUseID); index >= 0 {
			return rows, index
		}
	}
	return rows, newestRow(rows)
}

func (chatModel model) selectedCall() *toolCall {
	rows, index := chatModel.selection()
	if index < 0 {
		return nil
	}
	return rows[index].call
}

// paneHeights splits the pane below its tab bar into list, rule and detail.
func paneHeights(height, rowCount int) (int, int) {
	available := max(height-1, 2)
	listHeight := min(max(rowCount, 1), max(available*2/5, 3), available-1)
	return listHeight, max(available-listHeight-1, 0)
}

func (chatModel model) detailHeight() int {
	if chatModel.pane.fullscreen {
		return chatModel.bodyHeight()
	}
	rows, _ := chatModel.selection()
	_, detailHeight := paneHeights(chatModel.bodyHeight(), len(rows))
	return detailHeight
}

func (chatModel model) detailWidth() int {
	if chatModel.pane.fullscreen {
		return chatModel.width
	}
	return chatModel.paneWidth()
}

// syncPane keeps the selected row in view and starts another call's
// detail at its top.
func (chatModel *model) syncPane() {
	rows, index := chatModel.selection()
	listHeight, _ := paneHeights(chatModel.bodyHeight(), len(rows))
	offset := chatModel.pane.listOffset
	if index >= 0 {
		top := index
		// Show the turn header above a turn's first call.
		if top > 0 && rows[top-1].call == nil {
			top--
		}
		offset = min(offset, top)
		offset = max(offset, index-listHeight+1)
	}
	chatModel.pane.listOffset = max(min(offset, len(rows)-listHeight), 0)
	selectedID := ""
	if index >= 0 {
		selectedID = rows[index].call.called.ID
	}
	if selectedID != chatModel.pane.detailFor {
		chatModel.pane.detailFor, chatModel.pane.detailOffset = selectedID, 0
	}
}

// requestChange renders the selected edit or write call's diff once it ended.
func (chatModel *model) requestChange() tea.Cmd {
	if !chatModel.pane.open || chatModel.pane.tab != toolsTab {
		return nil
	}
	call := chatModel.selectedCall()
	if call == nil || (call.kind() != domain.ToolEdit && call.kind() != domain.ToolWrite) || call.status() == callRunning {
		return nil
	}
	if _, requested := chatModel.changes[call.called.ID]; requested {
		return nil
	}
	change, known := changeOf(call, chatModel.transcript.rootDir)
	if !known {
		return nil
	}
	chatModel.changes[call.called.ID] = &renderedChange{pending: true}
	return renderChangeCmd(chatModel.ctx, chatModel.chat, call.called.ID, change)
}

func (chatModel model) handlePaneKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if chatModel.pane.tab == changesTab {
		if cmd, handled := chatModel.handleChangesKey(msg); handled {
			chatModel.layout(false)
			return chatModel, cmd
		}
	}
	if chatModel.pane.tab == agentsTab && chatModel.handleAgentsTabKey(msg.String()) {
		chatModel.layout(false)
		return chatModel, nil
	}
	keystroke := msg.String()
	var cmd tea.Cmd
	switch keystroke {
	case "esc":
		if chatModel.pane.fullscreen {
			chatModel.pane.fullscreen = false
		} else {
			chatModel.pane.open, chatModel.pane.focused = false, false
		}
	case "tab":
		if !chatModel.pane.fullscreen {
			chatModel.pane.tab = chatModel.nextTab()
		}
	case "shift+tab":
		chatModel.pane.focused, chatModel.pane.fullscreen = false, false
	case "pgdown":
		chatModel.scrollDetail(chatModel.detailHeight() - 1)
	case "pgup":
		chatModel.scrollDetail(1 - chatModel.detailHeight())
	}
	if chatModel.pane.tab == toolsTab {
		cmd = chatModel.handleToolsKey(keystroke)
	}
	chatModel.layout(false)
	return chatModel, cmd
}

func (chatModel *model) handleToolsKey(keystroke string) tea.Cmd {
	switch keystroke {
	case "f":
		chatModel.pane.changedOnly = !chatModel.pane.changedOnly
		return nil
	case "s":
		if chatModel.agent != "" {
			chatModel.notice = "s mixes subagents' calls into the main agent's list"
			return nil
		}
		chatModel.pane.subagentCalls = !chatModel.pane.subagentCalls
		return nil
	}
	rows, index := chatModel.selection()
	if index < 0 {
		return nil
	}
	call := rows[index].call
	expandable := call.isSubagent() && len(call.subagentCalls) > 0
	switch keystroke {
	case "j", "down":
		chatModel.pane.selectedID = rows[stepRow(rows, index, 1)].call.called.ID
	case "k", "up":
		chatModel.pane.selectedID = rows[stepRow(rows, index, -1)].call.called.ID
	case "enter":
		if call.isSubagent() && !chatModel.pane.fullscreen {
			chatModel.openAgent(call.called.ID)
		} else {
			chatModel.pane.fullscreen = true
		}
	case "l", "right":
		if expandable {
			chatModel.expand(call, true)
		}
	case "h", "left":
		if rows[index].depth > 0 {
			call = chatModel.transcript.calls[call.called.ParentToolUseID]
		}
		if call != nil && call.isSubagent() {
			chatModel.expand(call, false)
		}
	case "d":
		chatModel.showCallChanges(call)
	case "y":
		if call.kind() == domain.ToolCommand {
			chatModel.notice = "command copied"
			return tea.SetClipboard(call.commandCall().Command)
		}
	}
	return nil
}

// showCallChanges opens the Changes tab on what a call changed.
func (chatModel *model) showCallChanges(call *toolCall) {
	switch {
	case chatModel.agent != "":
		chatModel.notice = "a subagent's Changes are its own edits: d works in the main view"
		return
	case chatModel.diffPane.review.active():
		chatModel.notice = "finish or cancel the selection in Changes first"
		return
	}
	if _, known := chatModel.calls.snapshots.Call(call.called.ID); !known {
		chatModel.notice = "no snapshots of this call: it cannot change files"
		return
	}
	if !chatModel.calls.changedFiles(call.called.ID) {
		chatModel.notice = "this call changed no files"
		return
	}
	chatModel.diffPane.scope.kind, chatModel.diffPane.scope.toolUseID = port.ScopeToolCall, call.called.ID
	chatModel.diffPane.linesFocused = false
	chatModel.pane.tab, chatModel.pane.fullscreen = changesTab, false
}

func (chatModel *model) expand(call *toolCall, expanded bool) {
	if chatModel.pane.expanded == nil {
		chatModel.pane.expanded = map[string]bool{}
	}
	chatModel.pane.expanded[call.called.ID] = expanded
	chatModel.pane.selectedID = call.called.ID
}

func (chatModel *model) scrollDetail(delta int) {
	call := chatModel.selectedCall()
	if call == nil {
		return
	}
	lineCount := len(chatModel.detailLines(call, chatModel.detailWidth()))
	offset := chatModel.pane.detailOffset + delta
	chatModel.pane.detailOffset = max(min(offset, lineCount-chatModel.detailHeight()), 0)
}

// paneView is the pane as exactly height lines of width cells.
func (chatModel model) paneView(width, height int) []string {
	lines := []string{chatModel.tabBar(width)}
	if chatModel.pane.tab == changesTab {
		lines = append(lines, chatModel.changesLines(width, height-1)...)
		return fitBlock(lines, width, height)
	}
	if chatModel.pane.tab == agentsTab {
		lines = append(lines, chatModel.agentsTabLines(width, height-1)...)
		return fitBlock(lines, width, height)
	}
	rows, index := chatModel.selection()
	if index < 0 {
		message := "No tool calls yet."
		if chatModel.pane.changedOnly {
			message = "No tool call changed files. f lists all."
		}
		lines = append(lines, dimStyle.Render(message))
		return fitBlock(lines, width, height)
	}
	listHeight, detailHeight := paneHeights(height, len(rows))
	end := min(chatModel.pane.listOffset+listHeight, len(rows))
	for rowIndex := chatModel.pane.listOffset; rowIndex < end; rowIndex++ {
		row := rows[rowIndex]
		expanded := row.call != nil && chatModel.pane.expanded[row.call.called.ID]
		lines = append(lines, renderToolRow(row, chatModel.transcript.rootDir, width, rowIndex == index, expanded))
	}
	for len(lines) < listHeight+1 {
		lines = append(lines, "")
	}
	lines = append(lines, dimStyle.Render(strings.Repeat("─", width)))
	lines = append(lines, chatModel.detailWindow(rows[index].call, width, detailHeight)...)
	return fitBlock(lines, width, height)
}

func (chatModel model) detailWindow(call *toolCall, width, height int) []string {
	lines := chatModel.detailLines(call, width)
	offset := max(min(chatModel.pane.detailOffset, len(lines)-height), 0)
	return lines[offset:min(offset+height, len(lines))]
}

func (chatModel model) tabBar(width int) string {
	var tabs []string
	for _, tab := range chatModel.visibleTabs() {
		if tab != chatModel.pane.tab {
			tabs = append(tabs, dimStyle.Render(" "+tabLabels[tab]+" "))
			continue
		}
		style := lipgloss.NewStyle().Bold(true)
		if chatModel.pane.focused {
			style = style.Reverse(true)
		}
		tabs = append(tabs, style.Render("["+tabLabels[tab]+"]"))
	}
	bar := strings.Join(tabs, " ")
	scope := ""
	label := chatModel.toolsFilterLabel()
	switch chatModel.pane.tab {
	case changesTab:
		label = chatModel.scopeLabel()
	case agentsTab:
		label = chatModel.agentsSummary()
	}
	if label != "" {
		scope = " " + truncate(label, max(width-lipgloss.Width(bar)-6, 4)) + " "
	}
	fill := max(width-lipgloss.Width(bar)-1-lipgloss.Width(scope)-1, 0)
	if scope != "" {
		return bar + dimStyle.Render(" "+strings.Repeat("─", fill)) + scope + dimStyle.Render("─")
	}
	return bar + dimStyle.Render(" "+strings.Repeat("─", max(width-lipgloss.Width(bar)-1, 0)))
}

// toolsFilterLabel names the Tools tab's filters, empty for none.
func (chatModel model) toolsFilterLabel() string {
	var filters []string
	if chatModel.pane.changedOnly {
		filters = append(filters, "changed files only")
	}
	if chatModel.pane.subagentCalls && chatModel.agent == "" {
		filters = append(filters, "with subagents")
	}
	return strings.Join(filters, " · ")
}

// fitBlock makes lines exactly height lines of width cells.
func fitBlock(lines []string, width, height int) []string {
	fitted := make([]string, height)
	for index := range fitted {
		line := ""
		if index < len(lines) {
			line = lines[index]
		}
		fitted[index] = fitLine(line, width)
	}
	return fitted
}
