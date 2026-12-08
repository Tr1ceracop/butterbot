package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	drawerMinHeight = 6
	// reviewMinHeight keeps the page above the drawer usable.
	reviewMinHeight = 8
)

// drawerHeight is the height of the review page's drawer, the chat's end
// below a title line; 0 while it is closed.
func (chatModel model) drawerHeight() int {
	page := chatModel.reviewPage
	if !page.open || !page.drawerOpen {
		return 0
	}
	body := chatModel.bodyHeight()
	height := min(max(body*2/5, drawerMinHeight), body-reviewMinHeight)
	if height < 2 {
		return 0
	}
	return height
}

// transcriptWidth is the width the chat is laid out in: the chat's, or on
// the review page the drawer's.
func (chatModel model) transcriptWidth() int {
	if chatModel.reviewPage.open {
		return max(chatModel.width-2*chatMargin, 1)
	}
	return chatModel.chatContentWidth()
}

// drawerLines shows the chat's viewport, which layout sizes to the drawer
// while the review page is open, and a waiting permission prompt.
func (chatModel model) drawerLines(width int) []string {
	height := chatModel.drawerHeight()
	if height == 0 {
		return nil
	}
	title := " agent · " + chatModel.drawerState() + " "
	if !chatModel.viewport.AtBottom() {
		title += "· more below "
	}
	rule := dimStyle.Render("──") + statusStyle.Render(title) + dimStyle.Render(strings.Repeat("─", max(width-lipgloss.Width(title)-2, 0)))
	lines := []string{rule}
	margin := strings.Repeat(" ", chatMargin)
	for line := range strings.SplitSeq(chatModel.viewport.View(), "\n") {
		lines = append(lines, margin+line)
	}
	if prompt := chatModel.permissionView(); prompt != "" {
		for line := range strings.SplitSeq(prompt, "\n") {
			lines = append(lines, margin+line)
		}
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) drawerState() string {
	switch state := chatModel.state(); {
	case state == "idle" && chatModel.awaitingTurn:
		return "sent"
	case state != "":
		return state
	case chatModel.thinking:
		return "thinking"
	}
	return "working"
}

// handleDrawerKey takes the drawer's keys: a toggles it; while it is open
// ctrl+u / ctrl+d scroll it unless the Overview's detail has the focus, y
// / n answer a permission prompt and A turns the agent's answer into a
// draft.
func (chatModel *model) handleDrawerKey(keystroke string) (bool, tea.Cmd) {
	page := &chatModel.reviewPage
	if keystroke == "a" {
		page.drawerOpen = !page.drawerOpen
		return true, nil
	}
	if !page.drawerOpen {
		return false, nil
	}
	switch keystroke {
	case "A":
		if page.choosing || page.review == nil {
			return false, nil
		}
		return true, chatModel.adoptAnswer()
	case "ctrl+u", "ctrl+d":
		if page.detailTakesPaging() {
			return false, nil
		}
		if keystroke == "ctrl+u" {
			chatModel.viewport.ScrollUp(max(chatModel.viewport.Height()/2, 1))
		} else {
			chatModel.viewport.ScrollDown(max(chatModel.viewport.Height()/2, 1))
		}
	case "y", "n":
		if !chatModel.permissionWaiting() {
			return false, nil
		}
		chatModel.answerPermission(keystroke == "y")
	default:
		return false, nil
	}
	return true, nil
}

// detailTakesPaging: ctrl+d / ctrl+u page the Overview's detail while it
// has the focus, else the open drawer.
func (page reviewPage) detailTakesPaging() bool {
	return page.review != nil && !page.choosing && page.picker == nil && page.tab == reviewOverviewTab && page.overviewDetailFocused
}

// permissionWaiting tells whether a permission prompt, not a question,
// waits for y or n.
func (chatModel model) permissionWaiting() bool {
	return len(chatModel.permissions) > 0 && chatModel.shownQuestions() == nil
}

func (chatModel model) drawerKeys() []string {
	if !chatModel.reviewPage.drawerOpen {
		return []string{"a agent"}
	}
	keys := []string{"a hide agent"}
	if !chatModel.reviewPage.detailTakesPaging() {
		keys = append(keys, "ctrl+u/d scroll agent")
	}
	if _, known := chatModel.reviewPage.mergeRequest(); known && chatModel.reviewPage.asked != nil {
		keys = append(keys, "A answer to draft")
	}
	if chatModel.permissionWaiting() {
		keys = append([]string{"y allow", "n deny"}, keys...)
	}
	return keys
}

// reviewWaitingNote signals on the review page what the agent waits for.
func (chatModel model) reviewWaitingNote() string {
	switch {
	case len(chatModel.permissions) == 0:
		return ""
	case chatModel.shownQuestions() != nil:
		return "question waiting: esc to the chat"
	case chatModel.reviewPage.drawerOpen:
		return "permission waiting: y/n"
	}
	return "permission waiting: a shows it, esc to the chat"
}

// wheelDrawer scrolls the drawer when the wheel turns over it.
func (chatModel *model) wheelDrawer(row, delta int) bool {
	height := chatModel.drawerHeight()
	bodyRow := row - headerHeight - chatModel.commandLineHeight()
	if height == 0 || bodyRow < chatModel.bodyHeight()-height || bodyRow >= chatModel.bodyHeight() {
		return false
	}
	if delta < 0 {
		chatModel.viewport.ScrollUp(wheelLines)
	} else {
		chatModel.viewport.ScrollDown(wheelLines)
	}
	return true
}
