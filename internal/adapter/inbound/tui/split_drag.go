package tui

import "time"

// splitID names a pair of side-by-side parts with a separator the user can
// move: the chat and the pane, the Changes tab's sidebar and diff, the
// Overview's list and detail.
type splitID int

const (
	chatPaneSplit splitID = iota
	reviewChangesSplit
	reviewOverviewSplit
	splitCount
)

const (
	// splitSideMinWidth is the narrowest a moved separator leaves either side.
	splitSideMinWidth = 20
	// splitKeyStep is how far < and > move a separator.
	splitKeyStep        = 4
	doubleClickInterval = 400 * time.Millisecond
)

// splitDrag follows a press on a separator until the button is released;
// the last press tells a double click.
type splitDrag struct {
	active    bool
	split     splitID
	lastPress time.Time
	lastSplit splitID
}

// splitLeftWidth is a split's left side: the width the user chose, kept
// to splitSideMinWidth on each side, else defaultWidth. A window too
// narrow for both minimums keeps the default.
func (chatModel model) splitLeftWidth(split splitID, total, defaultWidth int) int {
	chosen := chatModel.splitWidths[split]
	if chosen <= 0 || total < 2*splitSideMinWidth+1 {
		return defaultWidth
	}
	return clampSplitWidth(chosen, total)
}

func clampSplitWidth(left, total int) int {
	return max(min(left, total-1-splitSideMinWidth), splitSideMinWidth)
}

// defaultSidebarWidth is the review page's left side unless the user moved
// its separator.
func (chatModel model) defaultSidebarWidth() int {
	return min(max(chatModel.width/3, 24), 48, max(chatModel.width-20, 1))
}

// splitLeftNow is a split's left width as drawn now.
func (chatModel model) splitLeftNow(split splitID) int {
	switch split {
	case chatPaneSplit:
		return chatModel.chatWidth()
	case reviewOverviewSplit:
		listWidth, _ := chatModel.overviewWidths()
		return listWidth
	}
	sidebarWidth, _ := chatModel.reviewWidths()
	return sidebarWidth
}

func (chatModel *model) setSplitWidth(split splitID, left int) {
	if chatModel.width < 2*splitSideMinWidth+1 {
		return
	}
	chatModel.splitWidths[split] = clampSplitWidth(left, chatModel.width)
}

// separatorAt tells which split's separator is drawn at a screen cell.
func (chatModel model) separatorAt(column, row int) (splitID, bool) {
	bodyRow := row - headerHeight - chatModel.commandLineHeight()
	if bodyRow < 0 || bodyRow >= chatModel.bodyHeight() {
		return 0, false
	}
	page := chatModel.reviewPage
	if page.open {
		if page.review == nil || page.choosing || page.submit != nil || page.picker != nil || (page.threadPane.open && page.tab == reviewChangesTab) {
			return 0, false
		}
		pageRow := bodyRow - reviewHeaderHeight
		if pageRow < 0 || pageRow >= chatModel.reviewBodyHeight() {
			return 0, false
		}
		if page.tab == reviewOverviewTab {
			listWidth, _ := chatModel.overviewWidths()
			onSeparator := chatModel.overviewSplit() && pageRow >= len(chatModel.overviewNoteLines()) && column == listWidth
			return reviewOverviewSplit, onSeparator
		}
		sidebarWidth, _ := chatModel.reviewWidths()
		return reviewChangesSplit, column == sidebarWidth
	}
	if chatModel.paneHasKeys() && chatModel.pane.fullscreen {
		return 0, false
	}
	return chatPaneSplit, chatModel.split() && column == chatModel.chatWidth()
}

// pressSeparator starts dragging the separator under the pointer; a
// double click puts it back where it was by default. It reports whether
// the press was on a separator.
func (chatModel *model) pressSeparator(column, row int) bool {
	split, onSeparator := chatModel.separatorAt(column, row)
	if !onSeparator {
		return false
	}
	drag := &chatModel.splitDrag
	now := time.Now()
	if drag.lastSplit == split && now.Sub(drag.lastPress) < doubleClickInterval {
		chatModel.splitWidths[split] = 0
		*drag = splitDrag{}
		return true
	}
	*drag = splitDrag{active: true, split: split, lastPress: now, lastSplit: split}
	return true
}

// dragSeparator moves the dragged separator to the pointer's column; a
// press that moved it is no first click of a double click.
func (chatModel *model) dragSeparator(column int) {
	drag := &chatModel.splitDrag
	if !drag.active || column == chatModel.splitLeftNow(drag.split) {
		return
	}
	drag.lastPress = time.Time{}
	chatModel.setSplitWidth(drag.split, column)
}

// stepSeparator moves a separator by splitKeyStep columns, left for a
// negative direction.
func (chatModel *model) stepSeparator(split splitID, direction int) {
	chatModel.setSplitWidth(split, chatModel.splitLeftNow(split)+direction*splitKeyStep)
}

func separatorDirection(keystroke string) (int, bool) {
	switch keystroke {
	case "<":
		return -1, true
	case ">":
		return 1, true
	}
	return 0, false
}
