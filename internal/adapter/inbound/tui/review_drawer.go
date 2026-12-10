package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// reviewMinHeight keeps the page above a permission prompt usable.
const reviewMinHeight = 8

// reviewPromptHeight is the height of the permission prompt below the
// review page; 0 while none waits.
func (chatModel model) reviewPromptHeight() int {
	if !chatModel.reviewPage.open || !chatModel.permissionWaiting() {
		return 0
	}
	height := strings.Count(chatModel.permissionView(), "\n") + 1
	return max(min(height, chatModel.bodyHeight()-reviewMinHeight), 0)
}

// transcriptWidth is the width the chat is laid out in.
func (chatModel model) transcriptWidth() int {
	return chatModel.chatContentWidth()
}

// reviewPromptLines shows a waiting permission prompt below the page.
func (chatModel model) reviewPromptLines(width int) []string {
	height := chatModel.reviewPromptHeight()
	if height == 0 {
		return nil
	}
	margin := strings.Repeat(" ", chatMargin)
	var lines []string
	for line := range strings.SplitSeq(chatModel.permissionView(), "\n") {
		lines = append(lines, margin+line)
	}
	return fitBlock(lines, width, height)
}

// handlePermissionKey answers a permission prompt waiting below the page
// with y or n.
func (chatModel *model) handlePermissionKey(keystroke string) (bool, tea.Cmd) {
	if (keystroke != "y" && keystroke != "n") || !chatModel.permissionWaiting() || chatModel.reviewPage.selection.composing {
		return false, nil
	}
	chatModel.answerPermission(keystroke == "y")
	return true, nil
}

// detailTakesPaging: ctrl+d / ctrl+u page the Overview's detail while it
// has the focus.
func (page reviewPage) detailTakesPaging() bool {
	return page.review != nil && !page.choosing && page.picker == nil && page.tab == reviewOverviewTab && page.overviewDetailFocused
}

// permissionWaiting tells whether a permission prompt, not a question,
// waits for y or n.
func (chatModel model) permissionWaiting() bool {
	return len(chatModel.permissions) > 0 && chatModel.shownQuestions() == nil
}

func (chatModel model) permissionKeys() []string {
	if chatModel.permissionWaiting() {
		return []string{"y allow", "n deny"}
	}
	return nil
}

// reviewWaitingNote signals on the review page what the agent waits for.
func (chatModel model) reviewWaitingNote() string {
	switch {
	case len(chatModel.permissions) == 0:
		return ""
	case chatModel.shownQuestions() != nil:
		return "question waiting: esc to the chat"
	}
	return "permission waiting: y/n"
}
