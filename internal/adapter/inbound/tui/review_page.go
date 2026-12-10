package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const (
	shortSHALength = 7
	// reviewHeaderHeight is the page's header lines, the branch's and the
	// merge request's, the tab bar and the rule below them.
	reviewHeaderHeight = 4
	// lineNumberWidth is a side-by-side cell's line number and its space.
	lineNumberWidth = 5
)

// reviewPage is :review, the review of a repo's checked-out branch over
// the whole body, in two tabs. Overview is the merge request with its
// description and comments. Changes is a sidebar of the branch's ranges
// (all changes, then each commit) and the shown range's files next to the
// selected file's diff with the threads and drafts on its lines.
type reviewPage struct {
	open bool
	// choosing lists the workspace's repos to pick one from.
	choosing   bool
	repoChoice int
	// repo is the repo under review; review is nil while it opens.
	repo    string
	review  port.BranchReview
	openErr error
	tab     reviewTab
	// tabKept keeps the tab shown across a reload instead of the default:
	// Overview with a merge request, else Changes.
	tabKept bool
	// overviewItem is the Overview list's selected entry, overviewListOffset
	// the list's first row shown. overviewDetailOffset scrolls the entry's
	// detail, the one overviewDetailFor names; another entry starts at the top.
	overviewItem          int
	overviewListOffset    int
	overviewDetailOffset  int
	overviewDetailFor     string
	overviewDetailFocused bool
	overview              *overviewCache
	diffs                 map[string]*reviewDiff
	// commit is the shown range: a commit's SHA, "" for all changes.
	commit string
	// path is the shown file; "" shows the range's first.
	path          string
	sidebarRow    int
	sidebarOffset int
	// toFiles moves the sidebar's selection to the first file once the
	// shown range's diff is there.
	toFiles     bool
	diffFocused bool
	// cursor indexes the shown file's unified rows, in both layouts; offset
	// counts rows of the layout shown.
	cursor int
	offset int
	// cursorFor is the range and file the cursor belongs to; another one
	// starts at its first change.
	cursorFor  string
	sideBySide bool
	// rightColumn is the side-by-side column the cursor keeps to.
	rightColumn bool
	selection   reviewState
	threadPane  threadPane
	// threads are the merge request's, outdated ones included.
	threads        []domain.Thread
	threadsErr     error
	threadsLoading bool
	// threadLines caches rendered threads; it is shared by the page's copies.
	threadLines map[threadLinesKey][]string
	// general are the merge request's comments not on a line.
	general        []domain.GeneralComment
	generalErr     error
	generalLoading bool
	// drafts are the user's draft comments on the merge request, as the
	// forge last listed them.
	drafts        []domain.ReviewDraft
	draftsErr     error
	draftsLoading bool
	// forgeBusy says what is being written to the forge, e.g. "saving
	// draft…" or "resolving thread…"; "" when nothing is.
	forgeBusy string
	// submit, when set, is the submit dialog over sidebar and diff.
	submit *submitDialog
	// picker, when set, lists the merge requests to choose from over
	// sidebar and diff.
	picker *mergeRequestPicker
	// withoutMergeRequest: the picker was left without choosing.
	withoutMergeRequest bool
	// jump, when set, shows its range and line once the diff is loaded.
	jump *reviewJump
	// reloading is the merge request chosen before a reload, chosen again
	// when the reloaded review still finds it.
	reloading *domain.MergeRequest
}

type reviewDiff struct {
	pending bool
	diff    domain.RenderedDiff
	err     error
}

type reviewOpenedMsg struct {
	repo   string
	review port.BranchReview
	err    error
}

type reviewDiffLoadedMsg struct {
	review port.BranchReview
	commit string
	diff   domain.RenderedDiff
	err    error
}

type sidebarKind int

const (
	allChangesEntry sidebarKind = iota
	commitEntry
	// filesEntry heads the shown range's files; it cannot be selected.
	filesEntry
	fileEntry
)

type sidebarEntry struct {
	kind      sidebarKind
	commit    string
	fileIndex int
}

func (entry sidebarEntry) selectable() bool {
	return entry.kind != filesEntry
}

// startReview opens :review on repoName, or with none on the only repo or
// the list of repos.
func (chatModel *model) startReview(repoName string) tea.Cmd {
	if chatModel.reviewer == nil {
		chatModel.notice = "review is not available here"
		return nil
	}
	repos := chatModel.chat.Workspace().Repos
	if repoName == "" {
		switch len(repos) {
		case 0:
			chatModel.notice = "no git repo in the workspace to review"
			return nil
		case 1:
			repoName = repos[0].Name
		default:
			chatModel.closeViews()
			chatModel.reviewPage = reviewPage{open: true, choosing: true}
			return nil
		}
	}
	if !slices.ContainsFunc(repos, func(repo domain.WorkspaceRepo) bool { return repo.Name == repoName }) {
		chatModel.notice = "no repo " + repoName + " in the workspace: :review lists them"
		return nil
	}
	chatModel.closeViews()
	chatModel.reviewPage = reviewPage{open: true, repo: repoName}
	return openReviewCmd(chatModel.ctx, chatModel.reviewer, repoName)
}

func openReviewCmd(ctx context.Context, reviewer port.Review, repoName string) tea.Cmd {
	return func() tea.Msg {
		review, err := reviewer.Open(ctx, repoName, port.ReviewOptions{})
		return reviewOpenedMsg{repo: repoName, review: review, err: err}
	}
}

func (chatModel *model) reviewOpened(msg reviewOpenedMsg) tea.Cmd {
	page := &chatModel.reviewPage
	if !page.open || page.choosing || page.repo != msg.repo || page.review != nil {
		return nil
	}
	page.openErr = msg.err
	if msg.err != nil {
		return nil
	}
	return chatModel.showReview(msg.review)
}

// showReview shows the review and loads its merge request's threads,
// drafts and general comments. With several merge requests and none chosen
// it chooses the one shown before a reload, else opens the picker.
func (chatModel *model) showReview(review port.BranchReview) tea.Cmd {
	page := &chatModel.reviewPage
	page.review, page.diffs, page.toFiles = review, map[string]*reviewDiff{}, true
	page.forgetRendered()
	reloading := page.reloading
	page.reloading = nil
	_, err := review.MergeRequest()
	if errors.Is(err, domain.ErrMergeRequestNotChosen) {
		if index := candidateIndex(review, reloading); index >= 0 {
			page.picker = &mergeRequestPicker{choice: index, choosing: true}
			return chooseMergeRequestCmd(chatModel.ctx, review, index)
		}
		if !page.withoutMergeRequest {
			page.picker = &mergeRequestPicker{}
		}
		return nil
	}
	if !page.tabKept && err == nil {
		page.tab = reviewOverviewTab
	}
	page.tabKept = false
	if err != nil {
		return nil
	}
	page.threadsLoading, page.draftsLoading, page.generalLoading = true, true, true
	return tea.Batch(loadThreadsCmd(chatModel.ctx, review), loadDraftsCmd(chatModel.ctx, review), loadGeneralCommentsCmd(chatModel.ctx, review))
}

// requestReviewDiff loads the shown range's diff once, and for the
// Overview's excerpts All changes.
func (chatModel *model) requestReviewDiff() tea.Cmd {
	page := &chatModel.reviewPage
	if !page.open || page.review == nil {
		return nil
	}
	ranges := []string{page.commit}
	if page.tab == reviewOverviewTab && page.commit != "" {
		ranges = append(ranges, "")
	}
	var cmds []tea.Cmd
	for _, commit := range ranges {
		if _, requested := page.diffs[commit]; requested {
			continue
		}
		page.diffs[commit] = &reviewDiff{pending: true}
		ctx, review := chatModel.ctx, page.review
		cmds = append(cmds, func() tea.Msg {
			diff, err := review.RenderDiff(ctx, commit)
			return reviewDiffLoadedMsg{review: review, commit: commit, diff: diff, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (chatModel *model) reviewDiffLoaded(msg reviewDiffLoadedMsg) {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return
	}
	if loaded, requested := page.diffs[msg.commit]; requested {
		loaded.pending, loaded.diff, loaded.err = false, msg.diff, msg.err
	}
}

func (page reviewPage) history() domain.BranchHistory {
	if page.review == nil {
		return domain.BranchHistory{}
	}
	return page.review.History()
}

// shownDiff is the shown range's diff once it loaded without error.
func (page reviewPage) shownDiff() (domain.RenderedDiff, bool) {
	loaded, requested := page.diffs[page.commit]
	if !requested || loaded.pending || loaded.err != nil {
		return domain.RenderedDiff{}, false
	}
	return loaded.diff, true
}

// shownFile is the file whose diff the page shows.
func (page reviewPage) shownFile() (domain.RenderedDiff, int, bool) {
	diff, loaded := page.shownDiff()
	if !loaded || len(diff.Files) == 0 {
		return domain.RenderedDiff{}, 0, false
	}
	for index, file := range diff.Files {
		if file.Path() == page.path {
			return diff, index, true
		}
	}
	return diff, 0, true
}

func (page reviewPage) shownRows() ([]domain.DiffRow, domain.FileDiff) {
	diff, fileIndex, known := page.shownFile()
	if !known {
		return nil, domain.FileDiff{}
	}
	return fileRows(diff, fileIndex), diff.Files[fileIndex]
}

func (page reviewPage) sidebarEntries() []sidebarEntry {
	entries := []sidebarEntry{{kind: allChangesEntry}}
	for _, commit := range page.history().Commits {
		entries = append(entries, sidebarEntry{kind: commitEntry, commit: commit.SHA})
	}
	if diff, loaded := page.shownDiff(); loaded && len(diff.Files) > 0 {
		entries = append(entries, sidebarEntry{kind: filesEntry})
		for index := range diff.Files {
			entries = append(entries, sidebarEntry{kind: fileEntry, fileIndex: index})
		}
	}
	return entries
}

// selectEntry selects a sidebar row; a file row shows its file at once, a
// range row waits for enter, so moving past ranges loads none of them.
func (page *reviewPage) selectEntry(entries []sidebarEntry, index int) {
	page.sidebarRow = index
	if entries[index].kind != fileEntry {
		return
	}
	if diff, loaded := page.shownDiff(); loaded {
		page.path = diff.Files[entries[index].fileIndex].Path()
	}
}

// showRange shows a range, "" for all changes, with the selection on its
// first file.
func (page *reviewPage) showRange(commit string) {
	if page.commit != commit {
		page.commit, page.path = commit, ""
	}
	page.toFiles = true
}

func (page *reviewPage) stepSidebar(delta int) {
	entries := page.sidebarEntries()
	for next := page.sidebarRow + delta; next >= 0 && next < len(entries); next += delta {
		if entries[next].selectable() {
			page.selectEntry(entries, next)
			return
		}
	}
}

// stepRange shows the range before (delta < 0) or after the shown one.
func (page *reviewPage) stepRange(delta int) {
	commits := page.history().Commits
	position := 0
	for index, commit := range commits {
		if commit.SHA == page.commit {
			position = index + 1
		}
	}
	next := clamp(position+delta, len(commits)+1)
	if next == 0 {
		page.showRange("")
		return
	}
	page.showRange(commits[next-1].SHA)
}

// moveCursor moves the cursor delta rows of the layout shown.
func (page *reviewPage) moveCursor(delta int) {
	rows, file := page.shownRows()
	if len(rows) == 0 {
		return
	}
	if !page.sideBySide {
		page.cursor = clamp(page.cursor+delta, len(rows))
		return
	}
	split := splitRows(rows, file)
	position := clamp(splitPosition(split, page.cursor)+delta, len(split))
	page.cursor = split[position].cell(page.rightColumn)
}

func (page *reviewPage) chooseColumn(right bool) {
	page.rightColumn = right
	rows, file := page.shownRows()
	if len(rows) == 0 {
		return
	}
	split := splitRows(rows, file)
	page.cursor = split[splitPosition(split, page.cursor)].cell(right)
}

// layoutLength is the line count of the shown file's layout and the
// cursor's line in it.
func (page reviewPage) layoutLength(layout reviewLayout) (int, int) {
	return len(layout.lines), layout.position(page.cursor)
}

// selectionSpan is the first and last layout line the selection, or the
// cursor, covers.
func (page reviewPage) selectionSpan(layout reviewLayout) (int, int) {
	from, to := page.selection.rangeOf(page.cursor)
	first, last := len(layout.lines), 0
	for index := from; index <= to; index++ {
		position := layout.position(index)
		first, last = min(first, position), max(last, position)
	}
	return min(first, last), last
}

// selectedLines are the diff lines the selection, or the cursor, covers.
func (page reviewPage) selectedLines() []domain.DiffLine {
	rows, file := page.shownRows()
	if len(rows) == 0 {
		return nil
	}
	from, to := page.selection.rangeOf(page.cursor)
	first, last, found := lineSpan(rows, file, from, to)
	if !found {
		return nil
	}
	return file.Lines()[first : last+1]
}

func (chatModel model) reviewWidths() (int, int) {
	sidebarWidth := chatModel.splitLeftWidth(reviewChangesSplit, chatModel.width, chatModel.defaultSidebarWidth())
	return sidebarWidth, max(chatModel.width-sidebarWidth-1, 1)
}

// reviewBodyHeight is the height of sidebar and diff, between the header
// and the drawer.
func (chatModel model) reviewBodyHeight() int {
	return max(chatModel.bodyHeight()-reviewHeaderHeight-chatModel.reviewPromptHeight(), 1)
}

// reviewRowsHeight is how many diff rows fit below the file's title and
// the fallback note, next to the comment editor when one is open.
func (chatModel model) reviewRowsHeight() int {
	height := chatModel.reviewBodyHeight() - 1
	if diff, _, known := chatModel.reviewPage.shownFile(); known && diff.Fallback != "" {
		height--
	}
	if chatModel.reviewPage.selection.composing && !chatModel.reviewPage.threadPane.open {
		height -= commentEditorHeight
	}
	return max(height, 1)
}

// syncReview keeps the sidebar's selection and the cursor in view; another
// file starts with the cursor on its first change.
func (chatModel *model) syncReview() {
	page := &chatModel.reviewPage
	if !page.open || page.review == nil {
		return
	}
	if page.tab == reviewOverviewTab {
		chatModel.syncOverview()
		return
	}
	entries := page.sidebarEntries()
	if _, loaded := page.shownDiff(); loaded && page.toFiles {
		page.toFiles = false
		if first := slices.IndexFunc(entries, func(entry sidebarEntry) bool { return entry.kind == fileEntry }); first >= 0 {
			page.sidebarRow = first
		}
	}
	page.sidebarRow = clamp(page.sidebarRow, len(entries))
	sidebarHeight := chatModel.reviewBodyHeight()
	page.sidebarOffset = min(page.sidebarOffset, page.sidebarRow)
	page.sidebarOffset = max(page.sidebarOffset, page.sidebarRow-sidebarHeight+1, 0)

	rows, file := page.shownRows()
	cursorFor := page.commit + "\x00" + file.Path()
	if page.cursorFor != cursorFor {
		page.cursorFor, page.offset, page.selection, page.threadPane = cursorFor, 0, reviewState{}, threadPane{}
		page.cursor = 0
		if len(rows) > 0 {
			page.cursor = firstChange(rows, file)
		}
	}
	page.cursor = clamp(page.cursor, len(rows))
	if len(rows) == 0 {
		page.diffFocused = false
	}
	layout := chatModel.reviewLayout()
	length, position := page.layoutLength(layout)
	rowsHeight := chatModel.reviewRowsHeight()
	offset := page.offset
	if page.diffFocused {
		offset = min(offset, position)
		offset = max(offset, position-rowsHeight+1)
	}
	first, last := page.selectionSpan(layout)
	offset = page.selection.keepInView(offset, first, last, rowsHeight)
	page.offset = max(min(offset, length-rowsHeight), 0)
	chatModel.syncThreadPane()
}

func (chatModel *model) scrollReview(delta int) {
	page := &chatModel.reviewPage
	if page.tab == reviewOverviewTab {
		chatModel.scrollOverviewDetail(delta)
		return
	}
	if page.threadPane.open {
		chatModel.scrollThreadPane(delta)
		return
	}
	rowsHeight := chatModel.reviewRowsHeight()
	// The open editor's comment is fixed: moving the cursor would only move
	// the highlighted selection away from it.
	if page.diffFocused && !page.selection.composing {
		page.moveCursor(delta)
	}
	layout := chatModel.reviewLayout()
	length, _ := page.layoutLength(layout)
	first, last := page.selectionSpan(layout)
	offset := page.selection.keepInView(page.offset+delta, first, last, rowsHeight)
	page.offset = max(min(offset, length-rowsHeight), 0)
}

func (chatModel *model) closeReview() {
	if chatModel.reviewPage.selection.active() {
		chatModel.dropComment(&chatModel.reviewPage.selection)
	}
	chatModel.closeSubmit()
	chatModel.reviewPage = reviewPage{}
}

func (chatModel *model) handleReviewKey(msg tea.KeyPressMsg) tea.Cmd {
	page := &chatModel.reviewPage
	if page.selection.composing && page.forgeBusy != "" {
		chatModel.notice = "wait: " + page.forgeBusy
		return nil
	}
	if page.selection.composing {
		return chatModel.handleCommentKey(msg)
	}
	if page.submit != nil {
		return chatModel.handleSubmitKey(msg)
	}
	keystroke := msg.String()
	if keystroke == ":" {
		return chatModel.openCommandLine()
	}
	if handled, cmd := chatModel.handlePermissionKey(keystroke); handled {
		return cmd
	}
	if page.choosing {
		return chatModel.handleRepoChoiceKey(keystroke)
	}
	if page.picker != nil {
		return chatModel.handleMergeRequestPickerKey(keystroke)
	}
	if page.review == nil {
		switch {
		case keystroke == "esc" || keystroke == "q":
			chatModel.closeReview()
		case keystroke == "r" && page.openErr != nil:
			*page = reviewPage{open: true, repo: page.repo, sideBySide: page.sideBySide}
			return openReviewCmd(chatModel.ctx, chatModel.reviewer, page.repo)
		}
		return nil
	}
	switch keystroke {
	case "1":
		page.tab = reviewOverviewTab
		chatModel.syncOverview()
		return nil
	case "2":
		page.tab = reviewChangesTab
		return nil
	case "S":
		chatModel.openSubmit()
		return nil
	case "M":
		chatModel.openMergeRequestPicker()
		return nil
	case "r":
		if page.selection.active() {
			chatModel.notice = "finish or cancel the selection first"
			return nil
		}
		repoName := page.repo
		var shown *domain.MergeRequest
		if mergeRequest, known := page.mergeRequest(); known {
			shown = &mergeRequest
		}
		*page = reviewPage{
			open: true, repo: repoName, sideBySide: page.sideBySide,
			withoutMergeRequest: page.withoutMergeRequest, reloading: shown, tab: page.tab, tabKept: true,
		}
		return openReviewCmd(chatModel.ctx, chatModel.reviewer, repoName)
	}
	if direction, separatorKey := separatorDirection(keystroke); separatorKey {
		switch {
		case page.tab == reviewChangesTab:
			chatModel.stepSeparator(reviewChangesSplit, direction)
		case chatModel.overviewSplit():
			chatModel.stepSeparator(reviewOverviewSplit, direction)
		default:
			chatModel.notice = "the window is too narrow for list and detail side by side"
		}
		return nil
	}
	if page.tab == reviewOverviewTab {
		return chatModel.handleOverviewKey(keystroke)
	}
	if page.threadPane.open {
		return chatModel.handleThreadPaneKey(keystroke)
	}
	switch keystroke {
	case "s":
		page.sideBySide = !page.sideBySide
		return nil
	case "[", "]":
		if page.selection.active() {
			chatModel.notice = "finish or cancel the selection first"
			return nil
		}
		if keystroke == "[" {
			page.stepRange(-1)
		} else {
			page.stepRange(1)
		}
		return nil
	case "pgdown":
		chatModel.scrollReview(chatModel.reviewRowsHeight() - 1)
		return nil
	case "pgup":
		chatModel.scrollReview(1 - chatModel.reviewRowsHeight())
		return nil
	}
	if page.diffFocused {
		return chatModel.handleReviewDiffKey(keystroke)
	}
	switch keystroke {
	case "j", "down":
		page.stepSidebar(1)
	case "k", "up":
		page.stepSidebar(-1)
	case "g", "home":
		page.selectEntry(page.sidebarEntries(), 0)
	case "G", "end":
		entries := page.sidebarEntries()
		page.selectEntry(entries, len(entries)-1)
	case "e":
		return chatModel.editReviewFile()
	case "enter", "l", "right", "tab":
		entries := page.sidebarEntries()
		if entry := entries[clamp(page.sidebarRow, len(entries))]; entry.kind != fileEntry && keystroke == "enter" {
			page.showRange(entry.commit)
			return nil
		}
		if rows, _ := page.shownRows(); len(rows) > 0 {
			page.diffFocused = true
		}
	case "esc", "q":
		chatModel.closeReview()
	}
	return nil
}

func (chatModel *model) handleReviewDiffKey(keystroke string) tea.Cmd {
	page := &chatModel.reviewPage
	rows, _ := page.shownRows()
	switch keystroke {
	case "j", "down":
		page.moveCursor(1)
	case "k", "up":
		page.moveCursor(-1)
	case "g", "home":
		page.cursor, page.offset = 0, 0
	case "G", "end":
		page.cursor = len(rows) - 1
		page.offset, _ = page.layoutLength(chatModel.reviewLayout())
	case "v":
		if page.selection.selecting {
			chatModel.dropComment(&page.selection)
		} else if len(rows) > 0 {
			page.selection = reviewState{selecting: true, anchor: page.cursor}
		}
	case "enter":
		if !page.selection.active() {
			chatModel.openThreadPane()
		}
	case "c":
		return chatModel.startReviewComment(false)
	case "m":
		return chatModel.startReviewDraft()
	case "e":
		return chatModel.editReviewFile()
	case "R":
		if view, found := chatModel.reviewCursorAgentThread(); found {
			_, file := page.shownRows()
			return chatModel.replyToThread(&page.selection, page.cursor, file, view)
		}
		return chatModel.replyOnCursor()
	case "A":
		return chatModel.answerToDraft()
	case "z":
		return chatModel.toggleCursorResolved()
	case "E", "X":
		drafts := page.cursorDrafts()
		if len(drafts) == 0 {
			chatModel.notice = "no draft on this line"
			return nil
		}
		if keystroke == "X" {
			return chatModel.deleteDraft(drafts[len(drafts)-1])
		}
		return chatModel.editDraft(drafts[len(drafts)-1])
	case "h", "left":
		switch {
		case page.sideBySide:
			page.chooseColumn(false)
		case !page.selection.active():
			page.diffFocused = false
		}
	case "l", "right":
		if page.sideBySide {
			page.chooseColumn(true)
		}
	case "tab":
		if !page.selection.active() {
			page.diffFocused = false
		}
	case "esc":
		if page.selection.active() {
			chatModel.dropComment(&page.selection)
		} else {
			page.diffFocused = false
		}
	case "q":
		if !page.selection.active() {
			chatModel.closeReview()
		}
	}
	return nil
}

// startReviewComment opens the editor on the selection, or on the
// cursor's row, for a comment to the agent on the shown commit or range,
// or for an MR draft.
func (chatModel *model) startReviewComment(draft bool) tea.Cmd {
	page := &chatModel.reviewPage
	if !draft && chatModel.stopped {
		chatModel.notice = "the agent stopped: comments cannot be sent"
		return nil
	}
	rows, file := page.shownRows()
	if len(rows) == 0 {
		return nil
	}
	from, to := page.selection.rangeOf(page.cursor)
	first, last, found := lineSpan(rows, file, from, to)
	if !found {
		chatModel.notice = "nothing to comment on: select diff lines"
		return nil
	}
	diffRange, err := page.review.Range(page.commit)
	if err != nil {
		chatModel.notice = "comment: " + err.Error()
		return nil
	}
	commits := domain.CommitRange{From: diffRange.From, To: diffRange.To, Single: page.commit != ""}
	return chatModel.openComment(&page.selection, page.cursor, pendingComment{file: file, commits: commits, from: first, to: last, draft: draft})
}

func (chatModel *model) handleRepoChoiceKey(keystroke string) tea.Cmd {
	page := &chatModel.reviewPage
	repos := chatModel.chat.Workspace().Repos
	switch keystroke {
	case "j", "down":
		page.repoChoice = clamp(page.repoChoice+1, len(repos))
	case "k", "up":
		page.repoChoice = clamp(page.repoChoice-1, len(repos))
	case "g", "home":
		page.repoChoice = 0
	case "G", "end":
		page.repoChoice = max(len(repos)-1, 0)
	case "enter":
		if page.repoChoice < len(repos) {
			return chatModel.startReview(repos[page.repoChoice].Name)
		}
	case "esc", "q":
		chatModel.closeReview()
	}
	return nil
}

func (chatModel model) reviewKeys() []string {
	page := chatModel.reviewPage
	layout := "s side by side"
	if page.sideBySide {
		layout = "s unified"
	}
	switch {
	case page.choosing:
		return append(append([]string{"j/k select", "enter review"}, chatModel.permissionKeys()...), "esc back")
	case page.picker != nil:
		escape := "esc without MR"
		if _, known := page.mergeRequest(); known {
			escape = "esc keep MR"
		}
		return append(append([]string{"j/k select", "enter use MR"}, chatModel.permissionKeys()...), escape)
	case page.submit != nil:
		return chatModel.submitKeys()
	case page.selection.composing && chatModel.inserting:
		return []string{"esc normal", "enter newline"}
	case page.selection.composing && page.selection.pending.draft:
		return []string{"i insert", "enter save draft", "esc cancel"}
	case page.selection.composing:
		return []string{"i insert", "enter send", "esc cancel"}
	}
	keys := chatModel.permissionKeys()
	_, withMergeRequest := page.mergeRequest()
	if withMergeRequest {
		keys = append(keys, "S submit")
	}
	if page.review != nil && len(page.review.MergeRequestCandidates()) > 1 {
		keys = append(keys, "M choose MR")
	}
	commentKeys := []string{"c ask agent"}
	if withMergeRequest {
		commentKeys = append(commentKeys, "m MR draft")
	}
	switch {
	case page.review == nil && page.openErr != nil:
		return append(keys, "r retry", "esc back")
	case page.review == nil:
		return append(keys, "esc back")
	case page.tab == reviewOverviewTab:
		return chatModel.overviewKeys(keys)
	case page.threadPane.open:
		return chatModel.threadPaneKeys(append(keys, layout))
	case page.selection.selecting:
		count := len(page.selectedLines())
		selected := append([]string{fmt.Sprintf("%d %s selected", count, plural(count, "line", "lines")), "j/k extend"}, commentKeys...)
		return append(selected, append(keys, "esc cancel")...)
	case page.diffFocused:
		lineKeys := append([]string{"j/k line", "v select"}, commentKeys...)
		if _, found := chatModel.reviewCursorAgentThread(); found {
			lineKeys = append(lineKeys, "R reply")
			if withMergeRequest && page.commit == "" {
				lineKeys = append(lineKeys, "A answer to draft")
			}
		} else if thread, found := page.cursorThread(); found {
			if !thread.NoReplies {
				lineKeys = append(lineKeys, "R reply")
			}
			if thread.Resolvable && thread.Resolved {
				lineKeys = append(lineKeys, "z unresolve")
			} else if thread.Resolvable {
				lineKeys = append(lineKeys, "z resolve")
			}
		}
		if len(page.cursorDrafts()) > 0 {
			lineKeys = append(lineKeys, "E edit draft", "X delete draft")
		}
		if len(chatModel.threadPaneContent(chatModel.threadPaneTextWidth())) > 0 {
			lineKeys = append(lineKeys, "enter threads")
		}
		lineKeys = append(lineKeys, "e open file")
		if page.sideBySide {
			lineKeys = append(lineKeys, "h/l column")
		}
		return append(append(lineKeys, keys...), layout, "[/] commit", "pgup/pgdown scroll", "esc files")
	}
	keys = append(keys, "[/] commit", layout, "1 overview", "r reload", "esc back")
	entries := page.sidebarEntries()
	if entries[clamp(page.sidebarRow, len(entries))].kind != fileEntry {
		return append([]string{"j/k select", "enter show", "tab lines"}, keys...)
	}
	return append([]string{"j/k select", "enter lines", "e open file"}, keys...)
}

// reviewLines is the page as height lines of width cells, a waiting
// permission prompt at its bottom.
func (chatModel model) reviewLines(width, height int) []string {
	prompt := chatModel.reviewPromptLines(width)
	pageHeight := max(height-len(prompt), 1)
	return fitBlock(append(chatModel.reviewPageLines(width, pageHeight), prompt...), width, height)
}

func (chatModel model) reviewPageLines(width, height int) []string {
	page := chatModel.reviewPage
	if page.choosing {
		return chatModel.repoChoiceLines(width, height)
	}
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	switch {
	case page.openErr != nil:
		lines := []string{margin + lipgloss.NewStyle().Bold(true).Render("Review of "+page.repo), ""}
		for _, line := range reviewErrorLines(page.openErr, inner) {
			lines = append(lines, margin+line)
		}
		return fitBlock(lines, width, height)
	case page.review == nil:
		return fitBlock([]string{margin + dimStyle.Render("loading the review of "+page.repo+"…")}, width, height)
	}
	lines := []string{chatModel.reviewHeader(width), margin + chatModel.mergeRequestHeader(inner), chatModel.reviewTabBar(width), dimStyle.Render(strings.Repeat("─", width))}
	bodyHeight := max(height-reviewHeaderHeight, 1)
	if page.submit != nil {
		return fitBlock(append(lines, chatModel.submitLines(width, bodyHeight)...), width, height)
	}
	if page.picker != nil {
		return fitBlock(append(lines, chatModel.mergeRequestPickerLines(width, bodyHeight)...), width, height)
	}
	if page.tab == reviewOverviewTab {
		return fitBlock(append(lines, chatModel.overviewLines(width, bodyHeight)...), width, height)
	}
	if page.threadPane.open {
		return fitBlock(append(lines, chatModel.threadPaneBody(bodyHeight)...), width, height)
	}
	sidebarWidth, mainWidth := chatModel.reviewWidths()
	sidebar := fitBlock(chatModel.reviewSidebarLines(sidebarWidth, bodyHeight), sidebarWidth, bodyHeight)
	main := fitBlock(chatModel.reviewDiffLines(mainWidth), mainWidth, bodyHeight)
	separator := dimStyle.Render("│")
	for index := range sidebar {
		lines = append(lines, sidebar[index]+separator+main[index])
	}
	return fitBlock(lines, width, height)
}

func reviewErrorLines(err error, width int) []string {
	switch {
	case errors.Is(err, domain.ErrNoCommits):
		return []string{dimStyle.Render("The branch has no commits yet.")}
	case errors.Is(err, domain.ErrNoDefaultBranch):
		return styledBlock("No branch to compare with: the branch has no upstream of another name, and there is no origin/HEAD, main or master.", width, warningStyle)
	}
	return styledBlock("review: "+err.Error(), width, errorStyle)
}

// reviewHeader names the repo, its branch and target, the compared
// commits, and on the right the shown range and layout.
func (chatModel model) reviewHeader(width int) string {
	page := chatModel.reviewPage
	history := page.history()
	count := len(history.Commits)
	left := lipgloss.NewStyle().Bold(true).Render(history.Repo.Name+" · "+page.headName()+" → "+history.Target) +
		dimStyle.Render(fmt.Sprintf(" · base %s · head %s · %d %s", shortSHA(history.Base), shortSHA(history.Head), count, plural(count, "commit", "commits")))
	right := "all changes"
	for index, commit := range history.Commits {
		if commit.SHA == page.commit {
			right = fmt.Sprintf("commit %d of %d · %s", index+1, count, shortSHA(commit.SHA))
		}
	}
	if page.sideBySide {
		right += " · side by side"
	}
	right = statusStyle.Render(right)
	margin := strings.Repeat(" ", chatMargin)
	room := max(width-2*chatMargin, 1)
	left = fitLine(left, max(room-lipgloss.Width(right)-1, 1))
	return margin + left + " " + right
}

func (chatModel model) reviewSidebarLines(width, height int) []string {
	page := chatModel.reviewPage
	entries := page.sidebarEntries()
	diff, _ := page.shownDiff()
	history := page.history()
	counts := page.threadCounts()
	unpushed := page.unpushed()
	var lines []string
	for index := page.sidebarOffset; index < min(page.sidebarOffset+height, len(entries)); index++ {
		entry := entries[index]
		selected := index == page.sidebarRow
		focused := selected && !page.diffFocused
		switch entry.kind {
		case filesEntry:
			lines = append(lines, dimStyle.Render(truncate(fmt.Sprintf("Files (%d)", len(diff.Files)), width)))
		case fileEntry:
			row := changeRow{repo: history.Repo.Name, fileIndex: entry.fileIndex}
			count := counts[diff.Files[entry.fileIndex].Path()]
			if count == 0 {
				lines = append(lines, renderChangeRow(diff, row, width, focused))
				break
			}
			badge := fmt.Sprintf(" ◆%d", count)
			badgeStyle := cardTitleStyle
			if focused {
				badgeStyle = selectedStyle
			}
			lines = append(lines, renderChangeRow(diff, row, max(width-lipgloss.Width(badge), 1), focused)+badgeStyle.Render(badge))
		default:
			lines = append(lines, rangeEntryLine(history, entry, page.commit == entry.commit, focused, unpushed[entry.commit], width))
		}
	}
	return lines
}

// rangeEntryLine is a sidebar row of a range: all changes or a commit,
// marked when its diff is shown, and with ↑ when the merge request's head
// lacks the commit.
func rangeEntryLine(history domain.BranchHistory, entry sidebarEntry, shown, focused, unpushed bool, width int) string {
	marker := "  "
	if shown {
		marker = "▸ "
	}
	label := lipgloss.NewStyle().Bold(true).Render("All changes")
	plainLabel := "All changes"
	if entry.kind == commitEntry {
		commit, _ := history.Commit(entry.commit)
		mark := ""
		if unpushed {
			mark = "↑ "
		}
		label = toolStyle.Render(shortSHA(commit.SHA)) + " " + warningStyle.Render(mark) + commit.Subject
		plainLabel = shortSHA(commit.SHA) + " " + mark + commit.Subject
	}
	if focused {
		return selectedStyle.Render(fitLine(marker+plainLabel, width))
	}
	return marker + label
}

func (chatModel model) reviewDiffLines(width int) []string {
	page := chatModel.reviewPage
	loaded, requested := page.diffs[page.commit]
	switch {
	case !requested || loaded.pending:
		return []string{dimStyle.Render("loading…")}
	case loaded.err != nil:
		return reviewErrorLines(loaded.err, width)
	case len(loaded.diff.Files) == 0 && page.commit == "":
		history := page.history()
		return []string{dimStyle.Render(truncate("No changes since "+history.Target+".", width))}
	case len(loaded.diff.Files) == 0:
		return []string{dimStyle.Render("The commit changed no files.")}
	}
	diff, fileIndex, _ := page.shownFile()
	file := diff.Files[fileIndex]
	stats := domain.StatsOf([]domain.FileDiff{file})
	title := lipgloss.NewStyle().Bold(true).Render(file.Path()) + dimStyle.Render(fmt.Sprintf(" · %d of %d · +%d −%d", fileIndex+1, len(diff.Files), stats.LinesAdded, stats.LinesRemoved))
	lines := []string{" " + title}
	if diff.Fallback != "" {
		lines = append(lines, dimStyle.Render(truncate("plain colours: "+diff.Fallback, width)))
	}
	rows := fileRows(diff, fileIndex)
	rowsHeight := chatModel.reviewRowsHeight()
	from, to := page.selection.rangeOf(page.cursor)
	selected := func(index int) bool { return page.selection.selecting && index >= from && index <= to }
	layout := chatModel.reviewLayout()
	_, editorAfter := page.selectionSpan(layout)
	leftWidth := (width - 1) / 2
	rightWidth := max(width-1-leftWidth, 1)
	marks := page.rangeMarks()
	for position := page.offset; position < min(page.offset+rowsHeight, len(layout.lines)); position++ {
		line := layout.lines[position]
		switch {
		case line.row < 0:
			lines = append(lines, fitLine(line.text, width))
		case !page.sideBySide:
			text := fitLine(rowText(rows[line.row]), max(width-diffGutterWidth, 1))
			if page.diffFocused && line.row == page.cursor {
				text = highlightCursor(text, max(width-diffGutterWidth, 1))
			}
			lines = append(lines, diffGutter(selected(line.row))+chatModel.reviewMarker(marks, file, rows[line.row], true, false)+text)
		case layout.split[line.row].full >= 0:
			full := layout.split[line.row].full
			text := fitLine(rowText(rows[full]), max(width-diffGutterWidth, 1))
			if page.diffFocused && full == page.cursor {
				text = highlightCursor(text, max(width-diffGutterWidth, 1))
			}
			lines = append(lines, diffGutter(selected(full))+" "+text)
		default:
			splitRow := layout.split[line.row]
			// A context line is in both columns: the cursor shows in the one it keeps to.
			shared := splitRow.left == splitRow.right
			cell := func(index int, right bool, cellWidth int) string {
				if index < 0 {
					return strings.Repeat(" ", cellWidth)
				}
				cursor := page.diffFocused && index == page.cursor && (!shared || right == page.rightColumn)
				return chatModel.splitCell(rows[index], file, right, cursor, diffGutter(selected(index)), chatModel.reviewMarker(marks, file, rows[index], false, right), cellWidth)
			}
			lines = append(lines, cell(splitRow.left, false, leftWidth)+dimStyle.Render("│")+cell(splitRow.right, true, rightWidth))
		}
		if page.selection.composing && !page.threadPane.open && line.row >= 0 && position == editorAfter {
			lines = append(lines, chatModel.commentEditorLines(width)...)
		}
	}
	return lines
}

// splitCell is one column's half of a side-by-side row: gutter, comment
// marker, the line's number on its side and the host's coloured row, the
// latter two highlighted under the cursor.
func (chatModel model) splitCell(row domain.DiffRow, file domain.FileDiff, right, cursor bool, gutter, marker string, width int) string {
	number := strings.Repeat(" ", lineNumberWidth)
	if row.Kind == domain.RowLine {
		line := file.Hunks[row.Hunk].Lines[row.Line]
		lineNumber := line.OldNo
		if right {
			lineNumber = line.NewNo
		}
		number = dimStyle.Render(fmt.Sprintf("%*d ", lineNumberWidth-1, lineNumber))
	}
	textWidth := max(width-diffGutterWidth-lineNumberWidth, 1)
	text := number + fitLine(rowText(row), textWidth)
	if cursor {
		text = highlightCursor(text, max(width-diffGutterWidth, 1))
	}
	return gutter + marker + text
}

func (chatModel model) repoChoiceLines(width, height int) []string {
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	lines := []string{lipgloss.NewStyle().Bold(true).Render("Review: choose a repo"), ""}
	repos := chatModel.chat.Workspace().Repos
	listHeight := max(height-len(lines), 1)
	choice := chatModel.reviewPage.repoChoice
	offset := max(choice-listHeight+1, 0)
	for index := offset; index < min(len(repos), offset+listHeight); index++ {
		repo := repos[index]
		branch := repo.Branch
		if branch == "" {
			branch = "detached HEAD"
		}
		if index == choice {
			lines = append(lines, selectedStyle.Render(fitLine("  "+repo.Name+"  "+branch, inner)))
			continue
		}
		lines = append(lines, "  "+repo.Name+"  "+dimStyle.Render(branch))
	}
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

// reviewRepoCompletions are what :review completes to: the workspace's repos.
func (chatModel model) reviewRepoCompletions() []string {
	if chatModel.reviewer == nil {
		return nil
	}
	var names []string
	for _, repo := range chatModel.chat.Workspace().Repos {
		names = append(names, repo.Name)
	}
	return names
}

func shortSHA(sha string) string {
	if len(sha) > shortSHALength {
		return sha[:shortSHALength]
	}
	return sha
}
