package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// threadView is a thread with the agent as shown: the logged one, with the
// user's messages the agent has not taken yet at its end.
type threadView struct {
	thread domain.AgentThread
	// queued counts the last messages, the user's, not logged yet.
	queued int
}

// threadViews are the session's threads, then the comments sent but not
// logged yet as threads of their own.
func (chatModel model) threadViews() []threadView {
	var views []threadView
	byID := map[string]int{}
	if chatModel.transcript.threads != nil {
		for _, thread := range chatModel.transcript.threads.List() {
			byID[thread.ID] = len(views)
			views = append(views, threadView{thread: thread})
		}
	}
	for _, comment := range chatModel.unlogged {
		message := domain.ThreadMessage{Author: domain.AuthorUser, Body: comment.Body}
		if comment.ReplyTo != "" {
			if index, known := byID[comment.ReplyTo]; known {
				views[index].thread.Messages = append(views[index].thread.Messages, message)
				views[index].queued++
			}
			continue
		}
		opening := comment
		views = append(views, threadView{queued: 1, thread: domain.AgentThread{
			Comment: &opening, Repo: comment.Repo, Path: comment.Path, Messages: []domain.ThreadMessage{message},
		}})
	}
	return views
}

func (chatModel model) threadView(threadID string) (threadView, bool) {
	for _, view := range chatModel.threadViews() {
		if view.thread.ID == threadID && threadID != "" {
			return view, true
		}
	}
	return threadView{}, false
}

// commentsLogged drops the unlogged comments a logged message holds.
func (chatModel *model) commentsLogged(comments []domain.ReviewComment) {
	for _, logged := range comments {
		for index, comment := range chatModel.unlogged {
			if comment.ReplyTo == logged.ReplyTo && comment.Repo == logged.Repo && comment.Path == logged.Path && comment.Body == logged.Body {
				chatModel.unlogged = append(chatModel.unlogged[:index:index], chatModel.unlogged[index+1:]...)
				break
			}
		}
	}
}

// threadCovers tells whether the thread is on a line of the repo's file: a
// comment's on the lines it excerpted, an annotation on its lines of the
// file's new version.
func threadCovers(thread domain.AgentThread, repo, path string, line domain.DiffLine) bool {
	if thread.Repo != repo || thread.Path != path {
		return false
	}
	if thread.Comment != nil {
		mark := markOf(repo, path, line)
		for _, commented := range thread.Comment.Excerpt {
			if markOf(repo, path, commented) == mark {
				return true
			}
		}
		return false
	}
	return line.Kind != domain.LineRemoved && line.NewNo >= thread.FirstLine && line.NewNo <= thread.LastLine
}

// threadSide is the side of the diff a thread's last line is on.
func threadSide(thread domain.AgentThread) domain.DiffSide {
	if thread.Comment != nil && len(thread.Comment.Excerpt) > 0 && thread.Comment.Excerpt[len(thread.Comment.Excerpt)-1].Kind == domain.LineRemoved {
		return domain.SideOld
	}
	return domain.SideNew
}

// threadPlacement lays threads out on a file's rows: each after the last
// row it covers.
type threadPlacement struct {
	after   map[int][]threadView
	covered map[int]bool
}

func placeThreads(views []threadView, file domain.FileDiff, rows []domain.DiffRow) threadPlacement {
	placement := threadPlacement{after: map[int][]threadView{}, covered: map[int]bool{}}
	for _, view := range views {
		last := -1
		for index, row := range rows {
			if row.Kind != domain.RowLine {
				continue
			}
			if threadCovers(view.thread, file.Repo, file.Path(), file.Hunks[row.Hunk].Lines[row.Line]) {
				last = index
				placement.covered[index] = true
			}
		}
		if last >= 0 {
			placement.after[last] = append(placement.after[last], view)
		}
	}
	return placement
}

// rowThreads are the threads covering a row, open ones first.
func rowThreads(views []threadView, file domain.FileDiff, row domain.DiffRow) []threadView {
	if row.Kind != domain.RowLine {
		return nil
	}
	line := file.Hunks[row.Hunk].Lines[row.Line]
	var open, resolved []threadView
	for _, view := range views {
		switch {
		case !threadCovers(view.thread, file.Repo, file.Path(), line):
		case view.thread.Resolved:
			resolved = append(resolved, view)
		default:
			open = append(open, view)
		}
	}
	return append(open, resolved...)
}

func threadLabel(thread domain.AgentThread) string {
	if thread.ID == "" {
		return "new comment"
	}
	return thread.ID
}

// threadLocation is "repo/path:lines" of a thread.
func threadLocation(thread domain.AgentThread) string {
	location := thread.Repo + "/" + thread.Path
	switch {
	case thread.Comment != nil:
		newLines, removedLines := thread.Comment.LineRanges()
		if newLines != "" {
			location += ":" + newLines
		} else if removedLines != "" {
			location += ":-" + removedLines
		}
	case thread.FirstLine == thread.LastLine:
		location += ":" + strconv.Itoa(thread.FirstLine)
	default:
		location += fmt.Sprintf(":%d-%d", thread.FirstLine, thread.LastLine)
	}
	return location
}

func authorName(message domain.ThreadMessage) string {
	if message.Author == domain.AuthorAgent {
		return "agent"
	}
	return "you"
}

// renderThreadView draws a thread like a merge request's: its messages in
// frames, or a resolved one as a line.
func renderThreadView(view threadView, width int) []string {
	thread := view.thread
	if len(thread.Messages) == 0 {
		return nil
	}
	if thread.Resolved {
		first := thread.Messages[0]
		summary := "✓ resolved · " + threadLabel(thread) + " · " + authorName(first) + ": " + firstLine(first.Body)
		if more := len(thread.Messages) - 1; more > 0 {
			summary += fmt.Sprintf(" (+%d)", more)
		}
		return []string{dimStyle.Render(truncate(summary, width))}
	}
	comments := make([]domain.ThreadComment, 0, len(thread.Messages))
	for index, message := range thread.Messages {
		author := authorName(message)
		switch {
		case index >= len(thread.Messages)-view.queued:
			author += dimStyle.Render(" · queued")
		case message.FromChat:
			author += dimStyle.Render(" · from the chat")
		}
		comments = append(comments, domain.ThreadComment{Author: author, Body: message.Body, CreatedAt: message.At})
	}
	badges := []string{cardTitleStyle.Render(threadLabel(thread))}
	if thread.ByAgent() {
		badges = append(badges, dimStyle.Render(fmt.Sprintf("L%d", thread.FirstLine)))
		if thread.LastLine > thread.FirstLine {
			badges[len(badges)-1] = dimStyle.Render(fmt.Sprintf("L%d–%d", thread.FirstLine, thread.LastLine))
		}
	}
	return discussionFrames(comments, badges, width)
}

// waitingLines mark a thread the agent has taken but not answered yet,
// with the spinner while it works.
func (chatModel model) waitingLines(view threadView, width int) []string {
	thread := view.thread
	if thread.Resolved || thread.Answered() || view.queued > 0 || thread.ByAgent() || len(thread.Messages) == 0 {
		return nil
	}
	if chatModel.busy && !chatModel.stopped {
		return []string{"  " + chatModel.spinner.View() + dimStyle.Render(truncate(" waiting for the agent…", max(width-4, 1)))}
	}
	return []string{dimStyle.Render(truncate("  waiting for the agent…", width))}
}

// threadReplyRefusal says why the user cannot answer the thread.
func threadReplyRefusal(view threadView) string {
	if view.thread.ID == "" {
		return "the comment is not with the agent yet"
	}
	return ""
}

// replyToThread opens the editor below the cursor's row for a reply in
// the thread.
func (chatModel *model) replyToThread(selection *reviewState, cursor int, file domain.FileDiff, view threadView) tea.Cmd {
	if reason := threadReplyRefusal(view); reason != "" {
		chatModel.notice = reason
		return nil
	}
	if selection.active() {
		chatModel.dropComment(selection)
	}
	return chatModel.openComment(selection, cursor, pendingComment{file: file, threadID: view.thread.ID})
}

func (chatModel *model) sendThreadReply(body string) tea.Cmd {
	selection := chatModel.commentSelection()
	threadID := selection.pending.threadID
	if err := chatModel.chat.ReplyToThread(chatModel.ctx, threadID, body); err != nil {
		chatModel.notice = "reply: " + err.Error()
		return nil
	}
	if view, found := chatModel.threadView(threadID); found {
		chatModel.unlogged = append(chatModel.unlogged, domain.ReviewComment{ReplyTo: threadID, Repo: view.thread.Repo, Path: view.thread.Path, Body: body})
	}
	chatModel.awaitingTurn = true
	chatModel.dropComment(selection)
	chatModel.notice = "reply sent"
	return nil
}

// changesThreads are the threads on the Changes tab's shown file.
func (chatModel model) changesCursorThread() (threadView, domain.FileDiff, bool) {
	diff, fileIndex, known := chatModel.selectedFile()
	if !known {
		return threadView{}, domain.FileDiff{}, false
	}
	rows := fileRows(diff, fileIndex)
	cursor := chatModel.diffPane.cursor
	if cursor < 0 || cursor >= len(rows) {
		return threadView{}, domain.FileDiff{}, false
	}
	file := diff.Files[fileIndex]
	threads := rowThreads(chatModel.threadViews(), file, rows[cursor])
	if len(threads) == 0 {
		return threadView{}, file, false
	}
	return threads[0], file, true
}

// threadStripLines shows the thread on the Changes tab's cursor line below
// the diff, threadStripHeight lines high.
func (chatModel model) threadStripLines(width int) []string {
	height := chatModel.threadStripHeight()
	if height == 0 {
		return nil
	}
	view, _, _ := chatModel.changesCursorThread()
	lines := append(renderThreadView(view, max(width-diffGutterWidth, 1)), chatModel.waitingLines(view, max(width-diffGutterWidth, 1))...)
	if len(lines) > height-1 {
		lines = append(lines[:height-2], dimStyle.Render(truncate("  … the thread goes on", width)))
	}
	indent := strings.Repeat(" ", diffGutterWidth)
	strip := []string{dimStyle.Render(strings.Repeat("┄", max(width, 1)))}
	for _, line := range lines {
		strip = append(strip, indent+line)
	}
	for len(strip) < height {
		strip = append(strip, "")
	}
	return strip
}

// threadStripHeight is a third of the tab while the cursor's line has a
// thread, fixed so the diff does not jump as the thread grows.
func (chatModel model) threadStripHeight() int {
	if chatModel.diffPane.review.composing {
		return 0
	}
	if _, _, found := chatModel.changesCursorThread(); !found {
		return 0
	}
	return max(chatModel.changesHeight()/3, 5)
}

// replyInChanges answers the thread on the Changes tab's cursor line.
func (chatModel *model) replyInChanges() tea.Cmd {
	view, file, found := chatModel.changesCursorThread()
	if !found {
		chatModel.notice = "no thread on this line"
		return nil
	}
	state := &chatModel.diffPane
	state.linesFocused = true
	return chatModel.replyToThread(&state.review, state.cursor, file, view)
}

// threadJump is where a jump to a thread or a line goes once its diff is
// loaded: the thread's last line, or the line of a file.
type threadJump struct {
	threadID string
	repo     string
	path     string
	line     int
	// fallback is the scope tried next when the file is not in the diff.
	fallback *changesScope
}

func (jump threadJump) matches(chatModel model, file domain.FileDiff, line domain.DiffLine) bool {
	if jump.threadID != "" {
		view, found := chatModel.threadView(jump.threadID)
		return found && threadCovers(view.thread, file.Repo, file.Path(), line)
	}
	return file.Repo == jump.repo && file.Path() == jump.path && line.Kind != domain.LineRemoved && line.NewNo == jump.line
}

// showThread shows a thread where it was made: on the review page for a
// comment made there, else in the Changes tab.
func (chatModel *model) showThread(threadID string) tea.Cmd {
	view, found := chatModel.threadView(threadID)
	if !found {
		chatModel.notice = "no thread " + threadID
		return nil
	}
	thread := view.thread
	jump := threadJump{threadID: threadID, repo: thread.Repo, path: thread.Path}
	if comment := thread.Comment; comment != nil && comment.Commits.To != "" {
		commit := ""
		if comment.Commits.Single {
			commit = comment.Commits.To
		}
		return chatModel.openReviewAt(thread.Repo, commit, jump)
	}
	scope := latestTurnScope()
	jump.fallback = &changesScope{kind: port.ScopeAgent}
	if comment := thread.Comment; comment != nil && comment.Turn > 0 {
		scope = changesScope{kind: port.ScopeTurn, turn: comment.Turn, latest: comment.Turn == chatModel.newestTurn()}
	}
	return chatModel.openChangesAt(scope, jump)
}

// openChangesAt shows the Changes tab's scope with the cursor on the
// jump's line once the diff is there.
func (chatModel *model) openChangesAt(scope changesScope, jump threadJump) tea.Cmd {
	state := &chatModel.diffPane
	if state.review.active() {
		chatModel.notice = "finish or cancel the selection first"
		return nil
	}
	if chatModel.reviewPage.open {
		chatModel.closeReview()
	}
	if chatModel.agent != "" {
		chatModel.openAgent("")
	}
	chatModel.openPane(changesTab)
	state.scope = scope
	state.selectedRepo, state.selectedPath, state.selectedIndex = jump.repo, jump.path, -1
	state.jump = &jump
	chatModel.layout(true)
	return nil
}

// applyChangesJump puts the cursor on the jump's line once the shown diff
// is loaded.
func (chatModel *model) applyChangesJump() {
	state := &chatModel.diffPane
	if state.jump == nil {
		return
	}
	loaded := chatModel.shownDiff()
	if loaded == nil || loaded.pending {
		return
	}
	jump := *state.jump
	state.jump = nil
	diff, fileIndex, known := chatModel.selectedFile()
	if loaded.err != nil || !known || diff.Files[fileIndex].Repo != jump.repo || diff.Files[fileIndex].Path() != jump.path {
		if jump.fallback != nil {
			state.scope = *jump.fallback
			state.selectedRepo, state.selectedPath, state.selectedIndex = jump.repo, jump.path, -1
			jump.fallback = nil
			state.jump = &jump
			return
		}
		chatModel.notice = jump.path + " is not among the changes shown"
		return
	}
	file := diff.Files[fileIndex]
	rows := fileRows(diff, fileIndex)
	target := -1
	for index, row := range rows {
		if row.Kind == domain.RowLine && jump.matches(*chatModel, file, file.Hunks[row.Hunk].Lines[row.Line]) {
			target = index
		}
	}
	if target < 0 {
		chatModel.notice = "the lines are not in this diff any more"
		return
	}
	state.cursor, state.linesFocused = target, true
}

// openReviewAt opens the review page on the repo's range, commit or all
// changes for "", with the cursor on the jump's line once it is loaded.
func (chatModel *model) openReviewAt(repo, commit string, jump threadJump) tea.Cmd {
	page := &chatModel.reviewPage
	var cmd tea.Cmd
	if !page.open || page.repo != repo || page.choosing {
		cmd = chatModel.startReview(repo)
		if !page.open {
			return cmd
		}
	} else if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	page.jump = &reviewJump{commit: commit, line: jump}
	chatModel.applyReviewJump()
	return cmd
}

type reviewJump struct {
	commit string
	line   threadJump
}

// applyReviewJump shows the jump's range and file with the cursor on its
// line once the page has the diff; a commit no longer in the branch's
// history gives way to all changes.
func (chatModel *model) applyReviewJump() {
	page := &chatModel.reviewPage
	if page.jump == nil || page.review == nil || page.picker != nil {
		return
	}
	jump := *page.jump
	if jump.commit != "" {
		if _, err := page.review.Range(jump.commit); err != nil {
			jump.commit = ""
		}
	}
	page.tab, page.tabKept = reviewChangesTab, true
	if page.commit != jump.commit {
		page.showRange(jump.commit)
	}
	loaded, requested := page.diffs[jump.commit]
	if !requested || loaded.pending {
		return
	}
	page.jump = nil
	if loaded.err != nil {
		return
	}
	for fileIndex, file := range loaded.diff.Files {
		if file.Path() != jump.line.path {
			continue
		}
		rows := fileRows(loaded.diff, fileIndex)
		target := -1
		for index, row := range rows {
			if row.Kind == domain.RowLine && jump.line.matches(*chatModel, file, file.Hunks[row.Hunk].Lines[row.Line]) {
				target = index
			}
		}
		page.path, page.toFiles = file.Path(), false
		page.cursorFor = page.commit + "\x00" + file.Path()
		page.cursor, page.diffFocused = max(target, 0), true
		entries := page.sidebarEntries()
		if position := slices.IndexFunc(entries, func(entry sidebarEntry) bool {
			return entry.kind == fileEntry && entry.fileIndex == fileIndex
		}); position >= 0 {
			page.sidebarRow = position
		}
		if target < 0 {
			chatModel.notice = "the lines are not in this diff any more"
		}
		return
	}
	chatModel.notice = jump.line.path + " is not in this diff"
}

// reviewThreadViews are the threads with the agent on the review page's
// repo.
func (chatModel model) reviewThreadViews() []threadView {
	var views []threadView
	for _, view := range chatModel.threadViews() {
		if view.thread.Repo == chatModel.reviewPage.repo {
			views = append(views, view)
		}
	}
	return views
}

// reviewCursorAgentThread is the thread with the agent on the review
// page's cursor row.
func (chatModel model) reviewCursorAgentThread() (threadView, bool) {
	page := chatModel.reviewPage
	rows, file := page.shownRows()
	if page.cursor < 0 || page.cursor >= len(rows) {
		return threadView{}, false
	}
	threads := rowThreads(chatModel.reviewThreadViews(), file, rows[page.cursor])
	if len(threads) == 0 {
		return threadView{}, false
	}
	return threads[0], true
}

// answerToDraft opens the MR draft editor on the lines of the cursor's
// thread with the agent, with the agent's last message in it.
func (chatModel *model) answerToDraft() tea.Cmd {
	page := &chatModel.reviewPage
	view, found := chatModel.reviewCursorAgentThread()
	if !found {
		chatModel.notice = "no thread with the agent on this line"
		return nil
	}
	if reason := page.draftRefusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	if page.commit != "" {
		chatModel.notice = "MR drafts only on All changes"
		return nil
	}
	answer := ""
	for _, message := range view.thread.Messages {
		if message.Author == domain.AuthorAgent {
			answer = strings.TrimSpace(message.Body)
		}
	}
	if answer == "" {
		chatModel.notice = "no answer from the agent yet"
		return nil
	}
	rows, file := page.shownRows()
	first, last := -1, -1
	for index, row := range rows {
		if row.Kind == domain.RowLine && threadCovers(view.thread, file.Repo, file.Path(), file.Hunks[row.Hunk].Lines[row.Line]) {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	starts := hunkStarts(file)
	flat := func(row domain.DiffRow) int { return starts[row.Hunk] + row.Line }
	return chatModel.openDraftEditor(file, flat(rows[first]), flat(rows[last]), "", answer)
}

// threadKeys puts "R reply" before keys while the Changes tab's cursor
// line has a thread.
func (chatModel model) threadKeys(keys ...string) []string {
	if _, _, found := chatModel.changesCursorThread(); found {
		return append([]string{"R reply"}, keys...)
	}
	return keys
}

// threadMarker is a Changes row's marker: the comments' one, or a bar on
// the lines of a thread the agent opened.
func (chatModel model) threadMarker(threads threadPlacement, file domain.FileDiff, row domain.DiffRow, index int) string {
	marker := chatModel.commentMarker(file, row)
	if marker == " " && threads.covered[index] {
		return renderMark(agentRangeMark)
	}
	return marker
}

// hoveredAgentThreads are the review page's threads with the agent that
// show expanded: those on the focused cursor's line. The others show only
// by their lines' markers.
func (chatModel model) hoveredAgentThreads(file domain.FileDiff, rows []domain.DiffRow) []threadView {
	page := chatModel.reviewPage
	if !page.diffFocused || page.threadPane.open || page.cursor < 0 || page.cursor >= len(rows) {
		return nil
	}
	return rowThreads(chatModel.reviewThreadViews(), file, rows[page.cursor])
}
