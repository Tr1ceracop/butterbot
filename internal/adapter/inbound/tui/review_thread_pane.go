package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// threadPaneOnlyBelow is the page width under which the thread pane takes
// the whole page instead of sharing it with the diff.
const threadPaneOnlyBelow = 100

// threadPane shows the threads on the diff cursor's line in a scrollable
// column; the diff cursor stays put while it is open.
type threadPane struct {
	open   bool
	offset int
	// following keeps the end in view as the threads grow.
	following bool
}

func (chatModel *model) openThreadPane() {
	page := &chatModel.reviewPage
	if len(chatModel.threadPaneContent(chatModel.threadPaneTextWidth())) == 0 {
		chatModel.notice = "no thread on this line"
		return
	}
	page.threadPane = threadPane{open: true}
	chatModel.syncThreadPane()
}

func (chatModel model) threadPaneOnly() bool {
	return chatModel.width < threadPaneOnlyBelow
}

// threadPaneWidths are the diff's and the pane's widths; the diff's is 0
// when the pane has the page to itself.
func (chatModel model) threadPaneWidths() (int, int) {
	if chatModel.threadPaneOnly() {
		return 0, chatModel.width
	}
	paneWidth := (chatModel.width - 1) / 2
	return chatModel.width - paneWidth - 1, paneWidth
}

// reviewDiffWidth is the width the diff is laid out in.
func (chatModel model) reviewDiffWidth() int {
	if chatModel.reviewPage.threadPane.open && !chatModel.threadPaneOnly() {
		diffWidth, _ := chatModel.threadPaneWidths()
		return diffWidth
	}
	_, diffWidth := chatModel.reviewWidths()
	return diffWidth
}

func (chatModel model) threadPaneTextWidth() int {
	_, paneWidth := chatModel.threadPaneWidths()
	return max(paneWidth-2*chatMargin, 1)
}

// threadPaneHeight is how many lines of threads fit below the pane's title
// and above the comment editor.
func (chatModel model) threadPaneHeight() int {
	height := chatModel.reviewBodyHeight() - 2
	if chatModel.reviewPage.selection.composing {
		height -= commentEditorHeight
	}
	return max(height, 1)
}

// threadPaneContent is every thread on the cursor's line: the merge
// request's with your draft replies, your drafts, and those with the agent.
func (chatModel model) threadPaneContent(width int) []string {
	page := chatModel.reviewPage
	rows, file := page.shownRows()
	if page.cursor < 0 || page.cursor >= len(rows) {
		return nil
	}
	row := rows[page.cursor]
	var lines []string
	add := func(block []string) {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, block...)
	}
	replies := page.replyDrafts()
	for _, thread := range rowAnchored(page.anchoredThreads(), file, row) {
		block := slices.Clone(page.paneThread(thread, width))
		for _, reply := range replies[thread.ID] {
			block = append(block, page.renderDraft(reply, width)...)
		}
		add(block)
	}
	for _, draft := range rowAnchored(page.draftAnchors(), file, row) {
		add(page.renderDraft(draft, width))
	}
	for _, view := range rowThreads(chatModel.reviewThreadViews(), file, row) {
		add(chatModel.agentThreadLines(view, width))
	}
	return lines
}

// paneThread is a merge request thread in full, resolved or not.
func (page reviewPage) paneThread(thread domain.Thread, width int) []string {
	if !thread.Resolved || len(thread.Comments) == 0 {
		return page.renderThread(thread, width)
	}
	return append([]string{dimStyle.Render("✓ resolved")}, discussionFrames(thread.Comments, nil, width)...)
}

// syncThreadPane closes the pane once the cursor's line has no thread and
// keeps its offset in range.
func (chatModel *model) syncThreadPane() {
	pane := &chatModel.reviewPage.threadPane
	if !pane.open {
		return
	}
	length := len(chatModel.threadPaneContent(chatModel.threadPaneTextWidth()))
	if length == 0 && !chatModel.reviewPage.selection.composing {
		*pane = threadPane{}
		return
	}
	last := max(length-chatModel.threadPaneHeight(), 0)
	if pane.following {
		pane.offset = last
	}
	pane.offset = max(min(pane.offset, last), 0)
	pane.following = pane.offset == last
}

func (chatModel *model) scrollThreadPane(delta int) {
	pane := &chatModel.reviewPage.threadPane
	pane.offset += delta
	pane.following = false
	chatModel.syncThreadPane()
}

func (chatModel *model) handleThreadPaneKey(keystroke string) tea.Cmd {
	page := &chatModel.reviewPage
	height := chatModel.threadPaneHeight()
	switch keystroke {
	case "j", "down":
		chatModel.scrollThreadPane(1)
	case "k", "up":
		chatModel.scrollThreadPane(-1)
	case "pgdown", "space":
		chatModel.scrollThreadPane(height - 1)
	case "pgup":
		chatModel.scrollThreadPane(1 - height)
	case "g", "home":
		page.threadPane.offset, page.threadPane.following = 0, false
	case "G", "end":
		page.threadPane.following = true
		chatModel.syncThreadPane()
	case "s":
		page.sideBySide = !page.sideBySide
	case "R", "A", "z", "E", "X":
		return chatModel.handleReviewDiffKey(keystroke)
	case "esc", "q", "enter":
		page.threadPane = threadPane{}
	}
	return nil
}

func (chatModel model) threadPaneKeys(keys []string) []string {
	page := chatModel.reviewPage
	_, withMergeRequest := page.mergeRequest()
	paneKeys := []string{"j/k scroll"}
	if _, found := chatModel.reviewCursorAgentThread(); found {
		paneKeys = append(paneKeys, "R reply")
		if withMergeRequest && page.commit == "" {
			paneKeys = append(paneKeys, "A answer to draft")
		}
	} else if thread, found := page.cursorThread(); found {
		if !thread.NoReplies {
			paneKeys = append(paneKeys, "R reply")
		}
		if thread.Resolvable && thread.Resolved {
			paneKeys = append(paneKeys, "z unresolve")
		} else if thread.Resolvable {
			paneKeys = append(paneKeys, "z resolve")
		}
	}
	if len(page.cursorDrafts()) > 0 {
		paneKeys = append(paneKeys, "E edit draft", "X delete draft")
	}
	return append(append(paneKeys, keys...), "pgup/pgdown page", "esc back")
}

// threadPaneLines is the pane: a title naming the cursor's line, the
// threads from the offset on, and the comment editor while one is written.
func (chatModel model) threadPaneLines(width, height int) []string {
	page := chatModel.reviewPage
	margin := strings.Repeat(" ", chatMargin)
	textWidth := max(width-2*chatMargin, 1)
	title := lipgloss.NewStyle().Bold(true).Render("Threads")
	rows, file := page.shownRows()
	if page.cursor >= 0 && page.cursor < len(rows) && rows[page.cursor].Kind == domain.RowLine {
		line := file.Hunks[rows[page.cursor].Hunk].Lines[rows[page.cursor].Line]
		location := fmt.Sprintf("%s:%d", file.Path(), line.NewNo)
		if line.Kind == domain.LineRemoved {
			location = fmt.Sprintf("%s:-%d", file.Path(), line.OldNo)
		}
		title += dimStyle.Render(" · " + location)
	}
	content := chatModel.threadPaneContent(textWidth)
	paneHeight := chatModel.threadPaneHeight()
	from := min(page.threadPane.offset, len(content))
	to := min(from+paneHeight, len(content))
	if from > 0 || to < len(content) {
		title += dimStyle.Render(fmt.Sprintf(" · %d–%d of %d", from+1, to, len(content)))
	}
	lines := []string{margin + fitLine(title, textWidth), ""}
	for _, line := range content[from:to] {
		lines = append(lines, margin+line)
	}
	if page.selection.composing {
		lines = fitBlock(lines, width, height-commentEditorHeight)
		lines = append(lines, chatModel.commentEditorLines(width)...)
	}
	return fitBlock(lines, width, height)
}

// threadPaneBody is the diff and the pane side by side, or the pane alone
// on a narrow page.
func (chatModel model) threadPaneBody(height int) []string {
	diffWidth, paneWidth := chatModel.threadPaneWidths()
	pane := chatModel.threadPaneLines(paneWidth, height)
	if diffWidth == 0 {
		return pane
	}
	diff := fitBlock(chatModel.reviewDiffLines(diffWidth), diffWidth, height)
	separator := dimStyle.Render("│")
	lines := make([]string, height)
	for index := range lines {
		lines[index] = diff[index] + separator + pane[index]
	}
	return lines
}
