package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type reviewTab int

const (
	reviewChangesTab reviewTab = iota
	reviewOverviewTab
)

// overviewSplitMinWidth is the narrowest page that shows the Overview's
// list and detail side by side; below it the detail covers the list while
// it has focus.
const overviewSplitMinWidth = 100

type reviewGeneralLoadedMsg struct {
	review   port.BranchReview
	comments []domain.GeneralComment
	err      error
}

func loadGeneralCommentsCmd(ctx context.Context, review port.BranchReview) tea.Cmd {
	return func() tea.Msg {
		comments, err := review.GeneralComments(ctx)
		return reviewGeneralLoadedMsg{review: review, comments: comments, err: err}
	}
}

func (chatModel *model) reviewGeneralLoaded(msg reviewGeneralLoadedMsg) {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return
	}
	page.generalLoading = false
	page.general, page.generalErr = msg.comments, msg.err
	page.forgetRendered()
}

// overviewItem is an entry of the Overview's list: a line thread, one of
// the user's drafts, a general comment, or with none of them the merge
// request's description (the branch's commits without a merge request).
type overviewItem struct {
	thread  *domain.Thread
	draft   *domain.ReviewDraft
	general *domain.GeneralComment
}

// anchor is the item's file and lines; false for one on no line.
func (item overviewItem) anchor() (string, domain.DiffSide, int, int, bool) {
	switch {
	case item.thread != nil:
		return item.thread.Path, item.thread.Side, item.thread.StartLine, item.thread.Line, true
	case item.draft != nil && item.draft.Comment.Line > 0:
		comment := item.draft.Comment
		return comment.Path, comment.Side, comment.StartLine, comment.Line, true
	}
	return "", domain.SideNew, 0, 0, false
}

// discussionID is the thread or general comment the item is, "" for
// another item.
func (item overviewItem) discussionID() string {
	switch {
	case item.thread != nil:
		return item.thread.ID
	case item.general != nil:
		return item.general.ID
	}
	return ""
}

func (item overviewItem) key() string {
	switch {
	case item.thread != nil:
		return "thread " + item.thread.ID
	case item.draft != nil:
		return "draft " + item.draft.ID
	case item.general != nil:
		return "general " + item.general.ID
	}
	return "description"
}

// overviewCache keeps the selected entry's detail rendered at one width;
// the page's copies share it, and a change of what it shows replaces it.
type overviewCache struct {
	key   overviewDetailKey
	lines []string
}

type overviewDetailKey struct {
	item  string
	width int
	// diffDone: All changes, which the excerpt comes from, loaded or failed.
	diffDone bool
}

// forgetRendered drops the threads, drafts and Overview detail rendered so
// far, after what they show changed.
func (page *reviewPage) forgetRendered() {
	page.threadLines = map[threadLinesKey][]string{}
	page.overview = &overviewCache{}
}

// overviewItems lists the description first, then the comments on files,
// then the general comments, then the replies to general comments the page
// does not have.
func (page reviewPage) overviewItems() []overviewItem {
	if page.review == nil {
		return nil
	}
	items := []overviewItem{{}}
	if _, known := page.mergeRequest(); !known {
		return items
	}
	for _, group := range page.commentsByFile() {
		items = append(items, group.items...)
	}
	for index := range page.general {
		items = append(items, overviewItem{general: &page.general[index]})
	}
	for index := range page.drafts {
		if draft := &page.drafts[index]; draft.Comment.Line <= 0 && !page.placedReply(*draft) {
			items = append(items, overviewItem{draft: draft})
		}
	}
	return items
}

type fileComments struct {
	path  string
	items []overviewItem
}

// commentsByFile groups the threads and drafts by file, the files by path;
// in a file they go by side, new first, then line, then threads before
// drafts before outdated threads.
func (page reviewPage) commentsByFile() []fileComments {
	type sorted struct {
		item overviewItem
		side domain.DiffSide
		line int
		rank int
	}
	byPath := map[string][]sorted{}
	for index := range page.threads {
		thread := &page.threads[index]
		rank := 0
		if thread.Outdated {
			rank = 2
		}
		byPath[thread.Path] = append(byPath[thread.Path], sorted{overviewItem{thread: thread}, thread.Side, thread.Line, rank})
	}
	for index := range page.drafts {
		draft := &page.drafts[index]
		comment := draft.Comment
		if comment.Line <= 0 || page.placedReply(*draft) {
			continue
		}
		byPath[comment.Path] = append(byPath[comment.Path], sorted{overviewItem{draft: draft}, comment.Side, comment.Line, 1})
	}
	groups := make([]fileComments, 0, len(byPath))
	for path, entries := range byPath {
		slices.SortStableFunc(entries, func(left, right sorted) int {
			switch {
			case left.side != right.side:
				return int(left.side) - int(right.side)
			case left.line != right.line:
				return left.line - right.line
			}
			return left.rank - right.rank
		})
		group := fileComments{path: path}
		for _, entry := range entries {
			group.items = append(group.items, entry.item)
		}
		groups = append(groups, group)
	}
	slices.SortFunc(groups, func(left, right fileComments) int { return strings.Compare(left.path, right.path) })
	return groups
}

// lineLabel names a comment's lines: "L12", "L12–15", "old L3".
func lineLabel(side domain.DiffSide, startLine, line int) string {
	label := "L" + strconv.Itoa(line)
	if startLine > 0 && startLine < line {
		label = "L" + strconv.Itoa(startLine) + "–" + strconv.Itoa(line)
	}
	if side == domain.SideOld {
		label = "old " + label
	}
	return label
}

// rowPart is a piece of a list row: its text and how it shows when the
// row is not highlighted.
type rowPart struct {
	text  string
	style lipgloss.Style
}

// overviewRowContent is a list row's pieces: the badges and the author,
// the body's first line, which gives way first when room is short, the
// count of replies, and the location for the row's end.
type overviewRowContent struct {
	lead  []rowPart
	body  rowPart
	trail []rowPart
	// path is the commented file, "" for none; lines is "L12–15", "old L3",
	// or "general", "" on the headline.
	path  string
	lines string
}

func (page reviewPage) overviewRowContent(item overviewItem) overviewRowContent {
	plain := lipgloss.NewStyle()
	bold := lipgloss.NewStyle().Bold(true)
	var content overviewRowContent
	badge := func(text string, style lipgloss.Style) {
		if text != "" {
			content.lead = append(content.lead, rowPart{text, style})
		}
	}
	discussion := func(comments []domain.ThreadComment) {
		if len(comments) > 0 {
			badge(comments[0].Author, bold)
			content.body = rowPart{firstLine(comments[0].Body), plain}
			if replies := len(comments) - 1; replies > 0 {
				content.trail = append(content.trail, rowPart{fmt.Sprintf("(+%d)", replies), dimStyle})
			}
		}
		if drafted := len(page.replyDrafts()[item.discussionID()]); drafted > 0 {
			content.trail = append(content.trail, rowPart{fmt.Sprintf("✎+%d", drafted), warningStyle.Bold(true)})
		}
	}
	switch {
	case item.thread != nil:
		thread := item.thread
		if thread.Outdated {
			badge("outdated", warningStyle)
		}
		if thread.Resolved {
			badge("✓", doneStyle)
		}
		discussion(thread.Comments)
		content.path, content.lines = thread.Path, lineLabel(thread.Side, thread.StartLine, thread.Line)
	case item.draft != nil:
		comment := item.draft.Comment
		badge("✎", warningStyle.Bold(true))
		if page.draftStale(*item.draft) {
			badge(staleLabel, errorStyle)
		}
		content.body = rowPart{firstLine(comment.Body), warningStyle}
		if comment.Line <= 0 && comment.ReplyTo == "" {
			content.lines = "general"
			break
		}
		if comment.Line <= 0 {
			content.lines = "reply"
			break
		}
		content.path, content.lines = comment.Path, lineLabel(comment.Side, comment.StartLine, comment.Line)
	case item.general != nil:
		badge(verdictBadge(item.general.Verdict))
		if item.general.Resolved {
			badge("✓", doneStyle)
		}
		discussion(item.general.Comments)
		content.lines = "general"
	default:
		badge("▤", cardTitleStyle)
		if mergeRequest, known := page.mergeRequest(); known {
			content.body = rowPart{mergeRequestLabel(mergeRequest) + " " + mergeRequest.Title, bold}
			break
		}
		content.body = rowPart{page.headName() + " → " + page.history().Target, bold}
	}
	return content
}

func (content overviewRowContent) location(pathRoom int) string {
	if content.path == "" {
		return content.lines
	}
	return shortenPath(content.path, pathRoom) + ":" + content.lines
}

// overviewBodyMinWidth is the least of a body a row keeps while it can
// shorten the path by whole directories instead.
const overviewBodyMinWidth = 12

// shorterPaths are the path without its leading directories, one more at
// a time: "…/domain/disposal.go", "…/disposal.go".
func shorterPaths(path string) []string {
	directories := strings.Split(path, "/")
	var shorter []string
	for index := 1; index < len(directories); index++ {
		shorter = append(shorter, "…/"+strings.Join(directories[index:], "/"))
	}
	return shorter
}

// shortenPath cuts a path to width cells from the left, by whole
// directories while that is enough.
func shortenPath(path string, width int) string {
	if lipgloss.Width(path) <= width {
		return path
	}
	for _, shorter := range shorterPaths(path) {
		if lipgloss.Width(shorter) <= width {
			return shorter
		}
	}
	runes := []rune(path)
	for len(runes) > 0 && lipgloss.Width(string(runes))+1 > width {
		runes = runes[1:]
	}
	return "…" + string(runes)
}

// arrange fits the row into room cells: the left part, plain and styled,
// and the location. The body is cut first, to overviewBodyMinWidth, then
// the path loses leading directories, then the body goes and the path is
// cut further, then the left part; the line range always stays.
func (content overviewRowContent) arrange(room int) (string, string, string) {
	join := func(parts []rowPart) (string, string) {
		plainTexts := make([]string, 0, len(parts))
		styled := make([]string, 0, len(parts))
		for _, part := range parts {
			if part.text == "" {
				continue
			}
			plainTexts = append(plainTexts, part.text)
			styled = append(styled, part.style.Render(part.text))
		}
		return strings.Join(plainTexts, " "), strings.Join(styled, " ")
	}
	withBody := func(body rowPart) []rowPart {
		return append(append(append([]rowPart{}, content.lead...), body), content.trail...)
	}
	leftPlain, leftStyled := join(withBody(content.body))
	location := content.location(lipgloss.Width(content.path))
	if location == "" || lipgloss.Width(leftPlain)+1+lipgloss.Width(location) <= room {
		return leftPlain, leftStyled, location
	}
	withoutBody, _ := join(withBody(rowPart{}))
	fixedWidth := lipgloss.Width(withoutBody)
	linesWidth := lipgloss.Width(content.lines)
	if content.path != "" {
		linesWidth++
	}
	bodyMinWidth := min(lipgloss.Width(content.body.text), overviewBodyMinWidth)
	paths := append([]string{content.path}, shorterPaths(content.path)...)
	for _, path := range paths {
		bodyRoom := room - fixedWidth - 1 - lipgloss.Width(path) - linesWidth - 1
		if bodyMinWidth > 0 && bodyRoom >= bodyMinWidth {
			body := content.body
			body.text = truncate(body.text, bodyRoom)
			leftPlain, leftStyled = join(withBody(body))
			return leftPlain, leftStyled, content.location(lipgloss.Width(path))
		}
	}
	leftPlain, leftStyled = join(withBody(rowPart{}))
	location = content.location(max(room-fixedWidth-1-linesWidth, 1))
	leftRoom := room - lipgloss.Width(location) - 1
	if lipgloss.Width(leftPlain) <= leftRoom {
		return leftPlain, leftStyled, location
	}
	if leftRoom < 2 {
		return "", "", location
	}
	return truncate(leftPlain, leftRoom), ansi.Truncate(leftStyled, leftRoom, "…"), location
}

func verdictBadge(verdict string) (string, lipgloss.Style) {
	switch verdict {
	case "":
		return "", dimStyle
	case "approved":
		return "✓ approved", doneStyle
	case "requested changes":
		return "✗ requested changes", errorStyle
	}
	return verdict, dimStyle
}

// overviewRow is a list row of width cells: highlighted while the list has
// focus, else marked with a bar when selected. The location ends the row.
func (page reviewPage) overviewRow(item overviewItem, width int, selected bool) string {
	room := max(width-1, 1)
	leftPlain, leftStyled, location := page.overviewRowContent(item).arrange(room)
	gap := ""
	if location != "" {
		gap = strings.Repeat(" ", max(room-lipgloss.Width(leftPlain)-lipgloss.Width(location), 1))
	}
	switch {
	case selected && !page.overviewDetailFocused:
		return selectedStyle.Render(fitLine(" "+leftPlain+gap+location, width))
	case selected:
		return fitLine(cardTitleStyle.Render("▌")+leftStyled+gap+dimStyle.Render(location), width)
	}
	return fitLine(" "+leftStyled+gap+dimStyle.Render(location), width)
}

// overviewSplit tells whether list and detail show side by side.
func (chatModel model) overviewSplit() bool {
	return chatModel.width >= overviewSplitMinWidth
}

// overviewWidths are the list's and the detail's widths: side by side as
// wide as the Changes tab's sidebar and diff by default, else each the
// whole page.
func (chatModel model) overviewWidths() (int, int) {
	if chatModel.overviewSplit() {
		listWidth := chatModel.splitLeftWidth(reviewOverviewSplit, chatModel.width, chatModel.defaultSidebarWidth())
		return listWidth, max(chatModel.width-listWidth-1, 1)
	}
	return chatModel.width, chatModel.width
}

// overviewDetailTextWidth is the detail's width inside its padding.
func (chatModel model) overviewDetailTextWidth() int {
	_, detailWidth := chatModel.overviewWidths()
	return max(detailWidth-2, 1)
}

// overviewNotes, above list and detail, say what keeps the page from
// working fully: a checkout off the MR's head, comments that are loading
// or did not load.
func (chatModel model) overviewNotes(width int) []string {
	page := chatModel.reviewPage
	mergeRequest, known := page.mergeRequest()
	if !known {
		return nil
	}
	var lines []string
	if warning := headWarning(page.review.HeadComparison(), mergeRequest); warning != "" {
		lines = append(lines, styledBlock("⚠ "+warning, width, warningStyle)...)
	}
	if page.history().Head != mergeRequest.HeadSHA {
		lines = append(lines, styledBlock("⚠ new drafts are blocked until the checkout is at the MR's head", width, warningStyle)...)
	}
	var loading []string
	for _, source := range []struct {
		name    string
		loading bool
		err     error
	}{{"threads", page.threadsLoading, page.threadsErr}, {"drafts", page.draftsLoading, page.draftsErr}, {"general comments", page.generalLoading, page.generalErr}} {
		switch {
		case source.loading:
			loading = append(loading, source.name)
		case source.err != nil:
			lines = append(lines, styledBlock(source.name+": "+source.err.Error(), width, errorStyle)...)
		}
	}
	if len(loading) > 0 {
		lines = append(lines, dimStyle.Render(truncate("loading "+strings.Join(loading, ", ")+"…", width)))
	}
	return lines
}

func (chatModel model) overviewNoteLines() []string {
	return chatModel.overviewNotes(max(chatModel.width-2*chatMargin, 1))
}

// overviewHeight is the height of list and detail, below the notes.
func (chatModel model) overviewHeight() int {
	return max(chatModel.reviewBodyHeight()-len(chatModel.overviewNoteLines()), 1)
}

// overviewLines draws the Overview: the notes, then the list next to the
// selected entry's detail, or one of them on a narrow page.
func (chatModel model) overviewLines(width, height int) []string {
	page := chatModel.reviewPage
	margin := strings.Repeat(" ", chatMargin)
	var lines []string
	for _, note := range chatModel.overviewNoteLines() {
		lines = append(lines, margin+note)
	}
	paneHeight := max(height-len(lines), 1)
	listWidth, detailWidth := chatModel.overviewWidths()
	switch {
	case chatModel.overviewSplit():
		list := chatModel.overviewListLines(listWidth, paneHeight)
		detail := chatModel.overviewDetailWindow(detailWidth, paneHeight)
		separator := dimStyle.Render("│")
		for index := range list {
			lines = append(lines, list[index]+separator+detail[index])
		}
	case page.overviewDetailFocused:
		lines = append(lines, chatModel.overviewDetailWindow(width, paneHeight)...)
	default:
		lines = append(lines, chatModel.overviewListLines(width, paneHeight)...)
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) overviewListLines(width, height int) []string {
	page := chatModel.reviewPage
	items := page.overviewItems()
	selected := clamp(page.overviewItem, len(items))
	var lines []string
	for index := page.overviewListOffset; index < min(page.overviewListOffset+height, len(items)); index++ {
		lines = append(lines, page.overviewRow(items[index], width, index == selected))
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) overviewDetailWindow(width, height int) []string {
	page := chatModel.reviewPage
	textWidth := max(width-2, 1)
	detail := chatModel.overviewDetailLines(textWidth)
	offset := max(min(page.overviewDetailOffset, len(detail)-height), 0)
	lines := make([]string, 0, height)
	for _, line := range detail[offset:min(offset+height, len(detail))] {
		lines = append(lines, " "+fitLine(line, textWidth)+" ")
	}
	return fitBlock(lines, width, height)
}

// syncOverview keeps the selected entry in the list's view, starts another
// entry's detail at its top and keeps an open editor in view.
func (chatModel *model) syncOverview() {
	page := &chatModel.reviewPage
	items := page.overviewItems()
	page.overviewItem = clamp(page.overviewItem, len(items))
	height := chatModel.overviewHeight()
	page.overviewListOffset = min(page.overviewListOffset, page.overviewItem)
	page.overviewListOffset = max(page.overviewListOffset, page.overviewItem-height+1, 0)
	page.overviewListOffset = max(min(page.overviewListOffset, len(items)-height), 0)
	selectedKey := ""
	if len(items) > 0 {
		selectedKey = items[page.overviewItem].key()
	}
	if selectedKey != page.overviewDetailFor {
		page.overviewDetailFor, page.overviewDetailOffset = selectedKey, 0
	}
	length := len(chatModel.overviewDetailLines(chatModel.overviewDetailTextWidth()))
	if page.selection.composing {
		page.overviewDetailOffset = length
	}
	page.overviewDetailOffset = max(min(page.overviewDetailOffset, length-height), 0)
}

// scrollOverviewDetail scrolls the detail by delta lines.
func (chatModel *model) scrollOverviewDetail(delta int) {
	page := &chatModel.reviewPage
	if page.selection.composing {
		return
	}
	length := len(chatModel.overviewDetailLines(chatModel.overviewDetailTextWidth()))
	page.overviewDetailOffset = max(min(page.overviewDetailOffset+delta, length-chatModel.overviewHeight()), 0)
}

func (chatModel *model) selectOverviewItem(index int) {
	page := &chatModel.reviewPage
	page.overviewItem = clamp(index, len(page.overviewItems()))
	chatModel.syncOverview()
}

// wheelOverview scrolls the detail under the pointer, or over the list
// moves the selection.
func (chatModel *model) wheelOverview(column, delta int) {
	page := &chatModel.reviewPage
	if page.submit != nil || page.picker != nil || page.selection.composing {
		return
	}
	listWidth, _ := chatModel.overviewWidths()
	overList := !page.overviewDetailFocused
	if chatModel.overviewSplit() {
		overList = column < listWidth
	}
	if overList {
		chatModel.selectOverviewItem(page.overviewItem + delta)
		return
	}
	chatModel.scrollOverviewDetail(delta * wheelLines)
}

func (chatModel *model) handleOverviewKey(keystroke string) tea.Cmd {
	page := &chatModel.reviewPage
	halfPage := max(chatModel.overviewHeight()/2, 1)
	fullPage := max(chatModel.overviewHeight()-1, 1)
	switch keystroke {
	case "ctrl+d":
		chatModel.scrollOverviewDetail(halfPage)
		return nil
	case "ctrl+u":
		chatModel.scrollOverviewDetail(-halfPage)
		return nil
	case "pgdown", "space":
		chatModel.scrollOverviewDetail(fullPage)
		return nil
	case "pgup":
		chatModel.scrollOverviewDetail(-fullPage)
		return nil
	case "enter":
		if item, selected := chatModel.selectedOverviewItem(); selected {
			chatModel.jumpToComment(item)
		}
		return nil
	case "e":
		if item, selected := chatModel.selectedOverviewItem(); selected {
			return chatModel.editOverviewFile(item)
		}
		return nil
	case "E", "X":
		item, selected := chatModel.selectedOverviewItem()
		draft, found := page.overviewDraft(item)
		if !selected || !found {
			chatModel.notice = "E and X work on your drafts (✎ draft) and draft replies (✎+)"
			return nil
		}
		if keystroke == "X" {
			return chatModel.deleteDraft(draft)
		}
		return chatModel.editDraftInOverview(draft)
	case "R":
		if item, selected := chatModel.selectedOverviewItem(); selected {
			return chatModel.replyInOverview(item)
		}
		return nil
	case "z":
		if item, selected := chatModel.selectedOverviewItem(); selected {
			return chatModel.toggleOverviewResolved(item)
		}
		return nil
	}
	if page.overviewDetailFocused {
		switch keystroke {
		case "j", "down":
			chatModel.scrollOverviewDetail(1)
		case "k", "up":
			chatModel.scrollOverviewDetail(-1)
		case "g", "home":
			page.overviewDetailOffset = 0
		case "G", "end":
			chatModel.scrollOverviewDetail(len(chatModel.overviewDetailLines(chatModel.overviewDetailTextWidth())))
		case "tab", "h", "left", "esc":
			page.overviewDetailFocused = false
		case "q":
			chatModel.closeReview()
		}
		return nil
	}
	switch keystroke {
	case "j", "down":
		chatModel.selectOverviewItem(page.overviewItem + 1)
	case "k", "up":
		chatModel.selectOverviewItem(page.overviewItem - 1)
	case "g", "home":
		chatModel.selectOverviewItem(0)
	case "G", "end":
		chatModel.selectOverviewItem(len(page.overviewItems()) - 1)
	case "tab", "l", "right":
		page.overviewDetailFocused = true
	case "esc", "q":
		chatModel.closeReview()
	}
	return nil
}

func (chatModel model) selectedOverviewItem() (overviewItem, bool) {
	items := chatModel.reviewPage.overviewItems()
	if len(items) == 0 {
		return overviewItem{}, false
	}
	return items[clamp(chatModel.reviewPage.overviewItem, len(items))], true
}

// jumpToComment shows a line comment in Changes on All changes, the merge
// request's diff, with the cursor on its (last) line. An outdated thread's
// line, or one outside the diff's hunks, gives way to the nearest line.
func (chatModel *model) jumpToComment(item overviewItem) {
	page := &chatModel.reviewPage
	path, side, startLine, line, onLine := item.anchor()
	switch {
	case item.general != nil:
		chatModel.notice = "a general comment is on no line"
		return
	case !onLine:
		chatModel.notice = "the description is on no line"
		return
	}
	if loaded, requested := page.diffs[""]; !requested || loaded.pending {
		chatModel.notice = "All changes is still loading"
		return
	} else if loaded.err != nil {
		chatModel.notice = "All changes: " + loaded.err.Error()
		return
	}
	location, inDiff := page.locateLines(path, side, startLine, line)
	if !inDiff {
		chatModel.notice = path + " is not in the diff any more"
		return
	}
	if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	if _, shown := page.showLines(location.file, location.first, location.last); !shown {
		chatModel.notice = path + ": no line of the diff to show"
		return
	}
	outdated := item.thread != nil && item.thread.Outdated
	switch {
	case outdated:
		chatModel.notice = "outdated: lines may have moved"
	case !location.exact:
		chatModel.notice = lineLabel(side, startLine, line) + " is outside the diff: the nearest line is shown"
	}
}

// editDraftInOverview opens the editor on a draft's text, below it in the
// detail.
func (chatModel *model) editDraftInOverview(draft domain.ReviewDraft) tea.Cmd {
	page := &chatModel.reviewPage
	refusal := page.draftRefusal
	if draft.Comment.ReplyTo != "" || draft.Comment.Line <= 0 {
		refusal = page.replyRefusal
	}
	if reason := refusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	page.selection = reviewState{composing: true, pending: pendingComment{draft: true, draftID: draft.ID, drafted: draft.Comment}}
	chatModel.commentInput.Reset()
	chatModel.commentInput.Placeholder = commentPlaceholder
	chatModel.commentInput.SetValue(draft.Comment.Body)
	chatModel.inserting = true
	return chatModel.commentInput.Focus()
}

// reviewTabBar names the tabs, the shown one highlighted, with what each
// holds.
func (chatModel model) reviewTabBar(width int) string {
	page := chatModel.reviewPage
	overview := "1 Overview"
	if _, known := page.mergeRequest(); known {
		comments := len(page.threads) + len(page.general)
		overview += fmt.Sprintf(" · %d %s", comments, plural(comments, "comment", "comments"))
		if drafts := len(page.drafts); drafts > 0 {
			overview += fmt.Sprintf(" · %d %s", drafts, plural(drafts, "draft", "drafts"))
		}
	}
	changes := "2 Changes"
	if diff, loaded := page.shownDiff(); loaded {
		changes += fmt.Sprintf(" · %d %s", len(diff.Files), plural(len(diff.Files), "file", "files"))
	}
	if threads := len(page.shownThreads()); threads > 0 {
		changes += fmt.Sprintf(" · ◆%d", threads)
	}
	tab := func(label string, shown bool) string {
		if shown {
			return selectedStyle.Render(" " + label + " ")
		}
		return dimStyle.Render(" " + label + " ")
	}
	line := tab(overview, page.tab == reviewOverviewTab) + " " + tab(changes, page.tab == reviewChangesTab)
	return strings.Repeat(" ", chatMargin) + fitLine(line, max(width-2*chatMargin, 1))
}

func (chatModel model) overviewKeys(keys []string) []string {
	page := chatModel.reviewPage
	lineKeys := []string{"j/k select"}
	if page.overviewDetailFocused {
		lineKeys = []string{"j/k scroll"}
	}
	if item, selected := chatModel.selectedOverviewItem(); selected {
		if _, _, _, _, onLine := item.anchor(); onLine {
			lineKeys = append(lineKeys, "enter show in diff", "e open file")
		}
		if item.thread != nil && !item.thread.NoReplies || item.general != nil && item.general.Replyable {
			lineKeys = append(lineKeys, "R reply")
		}
		if resolvable, resolved := item.resolution(); resolvable && resolved {
			lineKeys = append(lineKeys, "z unresolve")
		} else if resolvable {
			lineKeys = append(lineKeys, "z resolve")
		}
		if _, found := page.overviewDraft(item); found {
			lineKeys = append(lineKeys, "E edit draft", "X delete draft")
		}
	}
	if page.overviewDetailFocused {
		return append(append(lineKeys, keys...), "ctrl+d/u page", "2 changes", "r reload", "tab list", "esc list")
	}
	listKeys := []string{"tab detail", "ctrl+d/u scroll", "2 changes", "r reload", "esc back"}
	if page.drawerOpen {
		listKeys = slices.DeleteFunc(listKeys, func(key string) bool { return key == "ctrl+d/u scroll" })
	}
	return append(append(lineKeys, keys...), listKeys...)
}
