package tui

import (
	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const wheelLines = 3

type screenArea int

const (
	noArea screenArea = iota
	transcriptArea
	inputArea
	paneArea
	fullDetailArea
)

// pointer is a screen cell resolved to the part drawn there; column and
// row count from that part's top left corner.
type pointer struct {
	area   screenArea
	column int
	row    int
}

// pointerAt follows View's layout: the header, the command line while one
// is typed, the body and the status bar.
func (chatModel model) pointerAt(column, row int) pointer {
	bodyRow := row - headerHeight - chatModel.commandLineHeight()
	if bodyRow < 0 || bodyRow >= chatModel.bodyHeight() {
		return pointer{}
	}
	switch {
	case chatModel.paneHasKeys() && chatModel.pane.fullscreen:
		return pointer{area: fullDetailArea, column: column, row: bodyRow}
	case chatModel.split():
		chatWidth := chatModel.chatWidth()
		if column < chatWidth {
			return chatModel.chatPointer(column, bodyRow)
		}
		if column > chatWidth {
			return pointer{area: paneArea, column: column - chatWidth - 1, row: bodyRow}
		}
		return pointer{}
	case chatModel.paneHasKeys():
		return pointer{area: paneArea, column: column, row: bodyRow}
	}
	return chatModel.chatPointer(column, bodyRow)
}

func (chatModel model) chatPointer(column, bodyRow int) pointer {
	switch {
	case chatModel.usageOpen, chatModel.modelChoice.open, chatModel.sessionChoice.open, chatModel.mcpView.open, chatModel.forgesView.open:
		return pointer{}
	case bodyRow < chatModel.viewport.Height():
		return pointer{area: transcriptArea, column: column, row: bodyRow}
	case bodyRow >= chatModel.viewport.Height()+chatModel.promptHeight():
		return pointer{area: inputArea, column: column, row: bodyRow}
	}
	return pointer{}
}

// itemAt is the transcript item on a viewport row, -1 for none.
func (chatModel model) itemAt(viewportRow int) int {
	line := chatModel.viewport.YOffset() + viewportRow
	starts := chatModel.itemStarts
	for index := 0; index+1 < len(starts); index++ {
		if line >= starts[index] && line < starts[index+1] {
			return index
		}
	}
	return -1
}

// paneRegion is a part of the pane below its tab bar.
type paneRegion int

const (
	noRegion paneRegion = iota
	tabBarRegion
	listRegion
	detailRegion
)

// paneRegionAt tells what a pane row shows; for the list and the detail it
// also gives the row within them.
func (chatModel model) paneRegionAt(row int) (paneRegion, int) {
	if row == 0 {
		return tabBarRegion, 0
	}
	if chatModel.pane.tab == agentsTab {
		return listRegion, row - 1
	}
	var rowCount int
	paneHeight := chatModel.bodyHeight()
	if chatModel.pane.tab == toolsTab {
		rows, index := chatModel.selection()
		if index < 0 {
			return noRegion, 0
		}
		rowCount = len(rows)
	} else {
		loaded := chatModel.shownDiff()
		if chatModel.emptyReason() != "" || loaded == nil || loaded.pending || loaded.err != nil || len(loaded.diffs) == 0 {
			return noRegion, 0
		}
		rowCount = len(changeRows(loaded.diffs))
		if chatModel.changesNote() != "" {
			if row == 1 {
				return noRegion, 0
			}
			row--
		}
		paneHeight = chatModel.changesHeight()
	}
	listHeight, _ := paneHeights(paneHeight, rowCount)
	switch {
	case row <= listHeight:
		return listRegion, row - 1
	case row > listHeight+1:
		return detailRegion, row - listHeight - 2
	}
	return noRegion, 0
}

func (chatModel *model) click(column, row int) tea.Cmd {
	chatModel.notice = ""
	if chatModel.reviewPage.open {
		return nil
	}
	target := chatModel.pointerAt(column, row)
	switch target.area {
	case transcriptArea:
		itemIndex := chatModel.itemAt(target.row)
		if cmd, handled := chatModel.clickInItem(itemIndex, chatModel.lineInItem(itemIndex, target.row), target.column-chatMargin); handled {
			chatModel.layout(true)
			return cmd
		}
		chatModel.clickItem(itemIndex)
	case inputArea:
		if chatModel.pane.focused {
			chatModel.pane.focused = false
			chatModel.layout(false)
		}
	case paneArea:
		chatModel.pane.focused = true
		chatModel.clickPane(target.column, target.row)
		chatModel.layout(false)
	}
	return nil
}

// clickItem opens the Tools tab on a group's first call, or the Changes
// tab on a turn.
func (chatModel *model) clickItem(itemIndex int) {
	if itemIndex < 0 {
		return
	}
	items := chatModel.transcript.viewItems(chatModel.agent)
	if itemIndex >= len(items) {
		return
	}
	clicked := items[itemIndex]
	switch clicked.kind {
	case agentHeaderItem:
		chatModel.backToParent()
		return
	case groupItem:
		if len(clicked.group.calls) == 0 {
			return
		}
		chatModel.openPane(toolsTab)
		chatModel.pane.selectedID = clicked.group.calls[0].called.ID
	case turnItem:
		chatModel.openPane(changesTab)
		chatModel.showTurn(clicked.turn.Index)
	default:
		return
	}
	chatModel.layout(true)
}

func (chatModel *model) showTurn(turnIndex int) {
	state := &chatModel.diffPane
	if state.review.active() {
		chatModel.notice = "finish or cancel the selection first"
		return
	}
	state.scope.kind, state.scope.turn = port.ScopeTurn, turnIndex
	state.scope.latest = turnIndex == chatModel.newestTurn()
	state.linesFocused = false
}

func (chatModel *model) clickPane(column, row int) {
	region, regionRow := chatModel.paneRegionAt(row)
	switch region {
	case tabBarRegion:
		chatModel.clickTab(column)
	case listRegion:
		if chatModel.pane.tab == agentsTab {
			chatModel.clickAgentRow(regionRow)
		} else if chatModel.pane.tab == toolsTab {
			chatModel.clickToolRow(regionRow)
		} else if !chatModel.diffPane.review.active() {
			chatModel.clickFileRow(regionRow)
		}
	case detailRegion:
		if chatModel.pane.tab == changesTab && !chatModel.diffPane.review.composing {
			chatModel.clickDiffRow(regionRow)
		}
	}
}

// clickTab follows tabBar's labels, each with a cell of decoration on
// both sides, and a space between.
func (chatModel *model) clickTab(column int) {
	start := 0
	for _, tab := range chatModel.visibleTabs() {
		end := start + len(tabLabels[tab]) + 2
		if column >= start && column < end {
			chatModel.pane.tab = tab
			return
		}
		start = end + 1
	}
}

func (chatModel *model) clickToolRow(listRow int) {
	rows, _ := chatModel.selection()
	rowIndex := chatModel.pane.listOffset + listRow
	if rowIndex < len(rows) && rows[rowIndex].call != nil {
		chatModel.pane.selectedID = rows[rowIndex].call.called.ID
	}
}

func (chatModel *model) clickFileRow(listRow int) {
	loaded := chatModel.shownDiff()
	rows := changeRows(loaded.diffs)
	rowIndex := chatModel.diffPane.listOffset + listRow
	if rowIndex >= len(rows) || rows[rowIndex].fileIndex < 0 {
		return
	}
	chatModel.diffPane.selectRow(loaded, rows, rowIndex)
	chatModel.diffPane.linesFocused = false
}

// clickDiffRow puts the cursor on a diff row; diffLines puts the fallback
// note above the rows.
func (chatModel *model) clickDiffRow(detailRow int) {
	diff, _, known := chatModel.selectedFile()
	if !known {
		return
	}
	if diff.Fallback != "" {
		detailRow--
	}
	state := &chatModel.diffPane
	rowIndex := state.diffOffset + detailRow
	if detailRow < 0 || detailRow >= chatModel.diffRowsHeight() || rowIndex >= len(chatModel.shownRows()) {
		return
	}
	state.linesFocused = true
	state.cursor = rowIndex
}

func (chatModel *model) wheel(column, row int, button tea.MouseButton) {
	var delta int
	switch button {
	case tea.MouseWheelUp:
		delta = -1
	case tea.MouseWheelDown:
		delta = 1
	default:
		return
	}
	if chatModel.reviewPage.open {
		switch {
		case chatModel.reviewPage.tab == reviewOverviewTab && chatModel.reviewPage.review != nil:
			chatModel.wheelOverview(column, delta)
		default:
			chatModel.scrollReview(delta * wheelLines)
		}
		chatModel.layout(false)
		return
	}
	target := chatModel.pointerAt(column, row)
	switch target.area {
	case transcriptArea:
		if delta < 0 {
			chatModel.viewport.ScrollUp(wheelLines)
		} else {
			chatModel.viewport.ScrollDown(wheelLines)
		}
		return
	case fullDetailArea:
		chatModel.scrollDetail(delta * wheelLines)
	case paneArea:
		chatModel.wheelPane(target.row, delta)
	default:
		return
	}
	chatModel.layout(false)
}

// wheelPane steps the list's selection, or scrolls the detail or diff.
func (chatModel *model) wheelPane(row, delta int) {
	region, _ := chatModel.paneRegionAt(row)
	switch {
	case region == listRegion && chatModel.pane.tab == agentsTab:
		chatModel.stepAgent(delta)
	case region == listRegion && chatModel.pane.tab == toolsTab:
		rows, index := chatModel.selection()
		chatModel.pane.selectedID = rows[stepRow(rows, index, delta)].call.called.ID
	case region == listRegion && !chatModel.diffPane.review.active():
		chatModel.diffPane.linesFocused = false
		chatModel.stepFile(delta)
	case region == detailRegion && chatModel.pane.tab == toolsTab:
		chatModel.scrollDetail(delta * wheelLines)
	case region == detailRegion:
		chatModel.scrollDiff(delta * wheelLines)
	}
}
