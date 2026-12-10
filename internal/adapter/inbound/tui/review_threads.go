package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// threadIndent sets a thread off from the diff row it is anchored on.
const threadIndent = 4

type reviewThreadsLoadedMsg struct {
	review  port.BranchReview
	threads []domain.Thread
	err     error
}

// threadAnchor is a line of a file on one side of the diff.
type threadAnchor struct {
	path string
	side domain.DiffSide
	line int
}

type threadLinesKey struct {
	id    string
	width int
}

func loadThreadsCmd(ctx context.Context, review port.BranchReview) tea.Cmd {
	return func() tea.Msg {
		threads, err := review.Threads(ctx)
		return reviewThreadsLoadedMsg{review: review, threads: threads, err: err}
	}
}

func (chatModel *model) reviewThreadsLoaded(msg reviewThreadsLoadedMsg) {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return
	}
	page.threadsLoading = false
	page.threads, page.threadsErr = msg.threads, msg.err
	page.forgetRendered()
}

func (page reviewPage) mergeRequest() (domain.MergeRequest, bool) {
	if page.review == nil {
		return domain.MergeRequest{}, false
	}
	mergeRequest, err := page.review.MergeRequest()
	return mergeRequest, err == nil
}

// shownThreads are the current threads on the shown range's diff. All
// changes is the merge request's diff, where every one is anchored. A
// commit's diff numbers its new side like the merge request's head only
// when it was the head the thread was made on.
func (page reviewPage) shownThreads() []domain.Thread {
	var shown []domain.Thread
	for _, thread := range page.threads {
		if thread.Outdated {
			continue
		}
		if page.commit == "" || thread.Side == domain.SideNew && thread.Commit == page.commit {
			shown = append(shown, thread)
		}
	}
	return shown
}

func (page reviewPage) outdatedThreads() []domain.Thread {
	var outdated []domain.Thread
	for _, thread := range page.threads {
		if thread.Outdated {
			outdated = append(outdated, thread)
		}
	}
	return outdated
}

func (page reviewPage) anchoredThreads() map[threadAnchor][]domain.Thread {
	anchored := map[threadAnchor][]domain.Thread{}
	for _, thread := range page.shownThreads() {
		anchor := threadAnchor{path: thread.Path, side: thread.Side, line: thread.Line}
		anchored[anchor] = append(anchored[anchor], thread)
	}
	return anchored
}

func (page reviewPage) threadCounts() map[string]int {
	counts := map[string]int{}
	for _, thread := range page.shownThreads() {
		counts[thread.Path]++
	}
	return counts
}

// rowAnchored are the threads or drafts on a diff row's line: on its old
// number unless it was added, on its new one unless it was removed. An
// old-side one may name the file by either path of a rename.
func rowAnchored[Anchored any](anchored map[threadAnchor][]Anchored, file domain.FileDiff, row domain.DiffRow) []Anchored {
	if row.Kind != domain.RowLine || len(anchored) == 0 {
		return nil
	}
	line := file.Hunks[row.Hunk].Lines[row.Line]
	var threads []Anchored
	if line.Kind != domain.LineAdded {
		threads = append(threads, anchored[threadAnchor{path: file.Path(), side: domain.SideOld, line: line.OldNo}]...)
		if file.OldPath != "" && file.OldPath != file.Path() {
			threads = append(threads, anchored[threadAnchor{path: file.OldPath, side: domain.SideOld, line: line.OldNo}]...)
		}
	}
	if line.Kind != domain.LineRemoved {
		threads = append(threads, anchored[threadAnchor{path: file.Path(), side: domain.SideNew, line: line.NewNo}]...)
	}
	return threads
}

// rangeMarks are the lines the shown threads and drafts cover, each line
// of a range included.
func (page reviewPage) rangeMarks() map[threadAnchor]commentMark {
	marks := map[threadAnchor]commentMark{}
	cover := func(path string, side domain.DiffSide, startLine, line int, mark commentMark) {
		if startLine <= 0 || startLine > line {
			startLine = line
		}
		for number := startLine; number <= line; number++ {
			anchor := threadAnchor{path: path, side: side, line: number}
			marks[anchor] = max(marks[anchor], mark)
		}
	}
	for _, thread := range page.shownThreads() {
		cover(thread.Path, thread.Side, thread.StartLine, thread.Line, threadMark)
	}
	for _, drafts := range page.draftAnchors() {
		for _, draft := range drafts {
			cover(draft.Comment.Path, draft.Comment.Side, draft.Comment.StartLine, draft.Comment.Line, draftMark)
		}
	}
	return marks
}

// reviewMarker is a row's marker cell on the review page: the threads' and
// drafts' bar on the side it shows (old with right false, new with right
// true, both in the unified layout), else the agent comments' marker.
func (chatModel model) reviewMarker(marks map[threadAnchor]commentMark, file domain.FileDiff, row domain.DiffRow, unified, right bool) string {
	if row.Kind != domain.RowLine {
		return " "
	}
	line := file.Hunks[row.Hunk].Lines[row.Line]
	mark := chatModel.commented[markOf(file.Repo, file.Path(), line)]
	for _, view := range chatModel.reviewThreadViews() {
		if view.thread.ByAgent() && threadCovers(view.thread, file.Repo, file.Path(), line) {
			mark = max(mark, agentRangeMark)
		}
	}
	if line.Kind != domain.LineAdded && (unified || !right) {
		mark = max(mark, marks[threadAnchor{path: file.Path(), side: domain.SideOld, line: line.OldNo}])
		if file.OldPath != "" && file.OldPath != file.Path() {
			mark = max(mark, marks[threadAnchor{path: file.OldPath, side: domain.SideOld, line: line.OldNo}])
		}
	}
	if line.Kind != domain.LineRemoved && (unified || right) {
		mark = max(mark, marks[threadAnchor{path: file.Path(), side: domain.SideNew, line: line.NewNo}])
	}
	return renderMark(mark)
}

// rangeLabel names the lines of a comment on several, for its header:
// "L12–15", "old L12–15" on the old side; "" for one line.
func rangeLabel(side domain.DiffSide, startLine, line int) string {
	if startLine <= 0 || startLine >= line {
		return ""
	}
	return " · " + lineLabel(side, startLine, line)
}

// reviewLayout is the shown file as laid out: each row of the layout
// (unified, or side by side) followed by the lines of the threads on it.
// The cursor and selection stay on diff rows; thread lines only take room.
type reviewLayout struct {
	lines []layoutLine
	// at is the layout line of each unified row, or side by side of each split row.
	at         []int
	sideBySide bool
	split      []splitRow
}

type layoutLine struct {
	// row is the unified or split row shown; -1 on a thread's line.
	row  int
	text string
}

// position is the layout line that shows a unified row.
func (layout reviewLayout) position(unifiedRow int) int {
	row := unifiedRow
	if layout.sideBySide {
		row = splitPosition(layout.split, unifiedRow)
	}
	if row < 0 || row >= len(layout.at) {
		return 0
	}
	return layout.at[row]
}

func (chatModel model) reviewLayout() reviewLayout {
	page := chatModel.reviewPage
	rows, file := page.shownRows()
	width := chatModel.reviewDiffWidth()
	anchored := page.anchoredThreads()
	drafts := page.draftAnchors()
	replies := page.replyDrafts()
	agentThreads := placeThreads(chatModel.hoveredAgentThreads(file, rows), file, rows)
	layout := reviewLayout{sideBySide: page.sideBySide}
	addLines := func(lines []string, indent int) {
		margin := strings.Repeat(" ", indent)
		for _, text := range lines {
			layout.lines = append(layout.lines, layoutLine{row: -1, text: margin + text})
		}
	}
	if !page.sideBySide {
		for index, row := range rows {
			layout.at = append(layout.at, len(layout.lines))
			layout.lines = append(layout.lines, layoutLine{row: index})
			for _, thread := range rowAnchored(anchored, file, row) {
				addLines(page.renderThread(thread, max(width-threadIndent, 1)), threadIndent)
				for _, reply := range replies[thread.ID] {
					addLines(page.renderDraft(reply, max(width-threadIndent, 1)), threadIndent)
				}
			}
			for _, draft := range rowAnchored(drafts, file, row) {
				addLines(page.renderDraft(draft, max(width-threadIndent, 1)), threadIndent)
			}
			for _, view := range agentThreads.after[index] {
				addLines(chatModel.agentThreadLines(view, max(width-threadIndent, 1)), threadIndent)
			}
		}
		return layout
	}
	layout.split = splitRows(rows, file)
	leftWidth := (width - 1) / 2
	rightWidth := max(width-1-leftWidth, 1)
	for position, splitRow := range layout.split {
		layout.at = append(layout.at, len(layout.lines))
		layout.lines = append(layout.lines, layoutLine{row: position})
		if splitRow.full >= 0 {
			continue
		}
		var threads []domain.Thread
		var rowDrafts []domain.ReviewDraft
		if splitRow.left >= 0 {
			threads = rowAnchored(anchored, file, rows[splitRow.left])
			rowDrafts = rowAnchored(drafts, file, rows[splitRow.left])
		}
		if splitRow.right >= 0 && splitRow.right != splitRow.left {
			threads = append(threads, rowAnchored(anchored, file, rows[splitRow.right])...)
			rowDrafts = append(rowDrafts, rowAnchored(drafts, file, rows[splitRow.right])...)
		}
		addInColumn := func(side domain.DiffSide, render func(width int) []string) {
			if side == domain.SideOld {
				addLines(render(max(leftWidth-threadIndent, 1)), threadIndent)
			} else {
				addLines(render(max(rightWidth-threadIndent, 1)), leftWidth+1+threadIndent)
			}
		}
		for _, thread := range threads {
			addInColumn(thread.Side, func(width int) []string { return page.renderThread(thread, width) })
			for _, reply := range replies[thread.ID] {
				addInColumn(thread.Side, func(width int) []string { return page.renderDraft(reply, width) })
			}
		}
		for _, draft := range rowDrafts {
			addInColumn(draft.Comment.Side, func(width int) []string { return page.renderDraft(draft, width) })
		}
		var rowViews []threadView
		if splitRow.left >= 0 {
			rowViews = agentThreads.after[splitRow.left]
		}
		if splitRow.right >= 0 && splitRow.right != splitRow.left {
			rowViews = append(slices.Clone(rowViews), agentThreads.after[splitRow.right]...)
		}
		for _, view := range rowViews {
			addInColumn(threadSide(view.thread), func(width int) []string { return chatModel.agentThreadLines(view, width) })
		}
	}
	return layout
}

// renderThread draws a thread in width cells, once per width: an open one
// with each comment in a frame, a resolved one as a single line.
func (page reviewPage) renderThread(thread domain.Thread, width int) []string {
	key := threadLinesKey{id: thread.ID, width: width}
	if cached, known := page.threadLines[key]; known {
		return cached
	}
	var lines []string
	switch {
	case len(thread.Comments) == 0:
	case thread.Resolved:
		first := thread.Comments[0]
		summary := "✓ resolved" + rangeLabel(thread.Side, thread.StartLine, thread.Line) + " · " + first.Author + ": " + firstLine(first.Body)
		if more := len(thread.Comments) - 1; more > 0 {
			summary += fmt.Sprintf(" (+%d)", more)
		}
		lines = []string{dimStyle.Render(truncate(summary, width))}
	default:
		var badges []string
		if thread.StartLine > 0 && thread.StartLine < thread.Line {
			badges = append(badges, dimStyle.Render(lineLabel(thread.Side, thread.StartLine, thread.Line)))
		}
		lines = discussionFrames(thread.Comments, badges, width)
	}
	if page.threadLines != nil {
		page.threadLines[key] = lines
	}
	return lines
}

// agentThreadLines are a thread with the agent and, while it is waited
// for, its spinner line, which changes on every tick and is not cached.
func (chatModel model) agentThreadLines(view threadView, width int) []string {
	lines := chatModel.reviewPage.renderAgentThread(view, width)
	if waiting := chatModel.waitingLines(view, width); len(waiting) > 0 {
		return append(slices.Clone(lines), waiting...)
	}
	return lines
}

// renderAgentThread draws a thread with the agent, once per state and width.
func (page reviewPage) renderAgentThread(view threadView, width int) []string {
	thread := view.thread
	key := threadLinesKey{id: fmt.Sprintf("agent\x00%s\x00%d\x00%d\x00%t\x00%s", thread.ID, len(thread.Messages), view.queued, thread.Resolved, thread.Path), width: width}
	if cached, known := page.threadLines[key]; known && thread.ID != "" {
		return cached
	}
	lines := renderThreadView(view, width)
	if page.threadLines != nil && thread.ID != "" {
		page.threadLines[key] = lines
	}
	return lines
}

// mergeRequestLabel is the merge request's number as its forge writes it.
func mergeRequestLabel(mergeRequest domain.MergeRequest) string {
	if mergeRequest.Forge == "gitlab" {
		return "!" + strconv.Itoa(mergeRequest.Number)
	}
	return "#" + strconv.Itoa(mergeRequest.Number)
}

// mergeRequestHeader is the page's second header line: the merge request
// and its threads, or why there is none.
func (chatModel model) mergeRequestHeader(width int) string {
	page := chatModel.reviewPage
	mergeRequest, err := page.review.MergeRequest()
	if err != nil {
		return dimStyle.Render(truncate(page.noMergeRequestReason(err), width))
	}
	state := mergeRequest.State
	if mergeRequest.Draft {
		state = "draft"
	}
	line := lipgloss.NewStyle().Bold(true).Render(mergeRequestLabel(mergeRequest)+" "+mergeRequest.Title) +
		dimStyle.Render(" · @"+mergeRequest.Author+" · "+state+" · "+mergeRequest.SourceBranch+" → "+mergeRequest.TargetBranch)
	switch {
	case page.threadsLoading:
		line += dimStyle.Render(" · loading threads…")
	case page.threadsErr != nil:
		line += errorStyle.Render(" · threads: " + page.threadsErr.Error())
	default:
		count, outdated := len(page.threads), len(page.outdatedThreads())
		text := fmt.Sprintf(" · %d %s", count, plural(count, "thread", "threads"))
		if outdated > 0 {
			text += fmt.Sprintf(" (%d outdated)", outdated)
		}
		line += dimStyle.Render(text)
	}
	line += chatModel.draftsSummary()
	warning := headWarning(page.review.HeadComparison(), mergeRequest)
	if warning == "" {
		return fitLine(line, width)
	}
	right := warningStyle.Render("⚠ " + warning)
	return fitLine(line, max(width-lipgloss.Width(right)-1, 1)) + " " + right
}
