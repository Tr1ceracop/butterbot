package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// askedComment is the last comment the review page sent to the agent, on
// the lines from..to of file, whose answer can become a draft.
type askedComment struct {
	comment  domain.ReviewComment
	file     domain.FileDiff
	from, to int
}

type reviewDraftsLoadedMsg struct {
	review port.BranchReview
	drafts []domain.ReviewDraft
	err    error
}

// reviewDraftWrittenMsg is the forge's answer to a draft saved or deleted,
// with the drafts as it lists them after.
type reviewDraftWrittenMsg struct {
	review  port.BranchReview
	deleted bool
	// location names the draft for the notice, see draftName.
	location string
	err      error
	drafts   []domain.ReviewDraft
	listErr  error
}

func loadDraftsCmd(ctx context.Context, review port.BranchReview) tea.Cmd {
	return func() tea.Msg {
		drafts, err := review.Drafts(ctx)
		return reviewDraftsLoadedMsg{review: review, drafts: drafts, err: err}
	}
}

func (chatModel *model) reviewDraftsLoaded(msg reviewDraftsLoadedMsg) {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return
	}
	page.draftsLoading = false
	page.showDrafts(msg.drafts, msg.err)
}

func (page *reviewPage) showDrafts(drafts []domain.ReviewDraft, err error) {
	page.drafts, page.draftsErr = drafts, err
	page.forgetRendered()
}

// writeDraftCmd runs write on the forge, then lists the drafts again, so
// the page shows them as the forge has them.
func writeDraftCmd(ctx context.Context, review port.BranchReview, deleted bool, location string, write func() error) tea.Cmd {
	return func() tea.Msg {
		written := reviewDraftWrittenMsg{review: review, deleted: deleted, location: location, err: write()}
		if written.err == nil {
			written.drafts, written.listErr = review.Drafts(ctx)
		}
		return written
	}
}

// reviewDraftWritten closes the editor on a saved draft; on an error it
// stays open with the text.
func (chatModel *model) reviewDraftWritten(msg reviewDraftWrittenMsg) {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return
	}
	page.forgeBusy = ""
	action := "save draft: "
	if msg.deleted {
		action = "delete draft: "
	}
	if msg.err != nil {
		chatModel.notice = action + draftErrorText(msg.err, page)
		return
	}
	page.showDrafts(msg.drafts, msg.listErr)
	if msg.deleted {
		chatModel.notice = msg.location + " deleted"
		return
	}
	if page.selection.composing && page.selection.pending.draft {
		chatModel.dropComment(&page.selection)
	}
	count := len(page.drafts)
	chatModel.notice = fmt.Sprintf("draft saved · %d %s · S submits", count, plural(count, "draft", "drafts"))
}

// draftRefusal says why no draft can be saved now, "" when one can: the
// forge anchors drafts on the merge request's head, which has to be the
// commit the page shows.
func (page reviewPage) draftRefusal() string {
	mergeRequest, err := page.review.MergeRequest()
	switch {
	case err != nil:
		return page.noMergeRequestReason(err)
	case page.submit != nil && page.submit.submitting:
		return "the review is being submitted"
	case page.forgeBusy != "":
		return "wait: " + page.forgeBusy
	case page.history().Head != mergeRequest.HeadSHA:
		warning := headWarning(page.review.HeadComparison(), mergeRequest)
		if warning == "" {
			warning = "local HEAD is not the MR head (pushed: " + shortSHA(mergeRequest.HeadSHA) + ")"
		}
		return "no MR drafts: " + warning
	}
	return ""
}

// headWarning says how the local HEAD differs from the head the merge
// request was pushed with; "" when it doesn't or git could not tell.
func headWarning(comparison domain.HeadComparison, mergeRequest domain.MergeRequest) string {
	pushed := " (pushed: " + shortSHA(mergeRequest.HeadSHA) + ")"
	switch comparison.Relation {
	case domain.HeadAhead:
		return "local HEAD ahead of the MR" + pushed
	case domain.HeadBehind:
		return fmt.Sprintf("MR is %d %s ahead of your checkout", comparison.Behind, plural(comparison.Behind, "commit", "commits")) + pushed
	case domain.HeadDiverged:
		return "MR diverged from your checkout" + pushed
	case domain.HeadNotFetched:
		return "MR head not fetched" + pushed
	}
	return ""
}

func (page reviewPage) unpushed() map[string]bool {
	unpushed := map[string]bool{}
	if page.review == nil {
		return unpushed
	}
	for _, sha := range page.review.HeadComparison().Unpushed {
		unpushed[sha] = true
	}
	return unpushed
}

// draftAnchors places the drafts on All changes, the merge request's diff
// they are anchored on; a commit's diff shows none.
func (page reviewPage) draftAnchors() map[threadAnchor][]domain.ReviewDraft {
	anchored := map[threadAnchor][]domain.ReviewDraft{}
	if page.commit != "" {
		return anchored
	}
	for _, draft := range page.drafts {
		if page.placedReply(draft) {
			continue
		}
		anchor := threadAnchor{path: draft.Comment.Path, side: draft.Comment.Side, line: draft.Comment.Line}
		anchored[anchor] = append(anchored[anchor], draft)
	}
	return anchored
}

// cursorDrafts are the drafts on the cursor's row, the replies to its
// threads included.
func (page reviewPage) cursorDrafts() []domain.ReviewDraft {
	rows, file := page.shownRows()
	if page.cursor < 0 || page.cursor >= len(rows) {
		return nil
	}
	drafts := rowAnchored(page.draftAnchors(), file, rows[page.cursor])
	replies := page.replyDrafts()
	for _, thread := range page.cursorThreads() {
		drafts = append(drafts, replies[thread.ID]...)
	}
	return drafts
}

// renderDraft draws a draft in a frame like a thread's, marked as the
// user's own and not yet published.
func (page reviewPage) renderDraft(draft domain.ReviewDraft, width int) []string {
	key := threadLinesKey{id: "draft " + draft.ID, width: width}
	if cached, known := page.threadLines[key]; known {
		return cached
	}
	comment := draft.Comment
	var lines []string
	if comment.ReplyTo != "" {
		lines = draftReplyFrame(comment.Body, width, page.staleBadges(draft)...)
	} else {
		var badges []string
		if comment.StartLine > 0 && comment.StartLine < comment.Line {
			badges = append(badges, warningStyle.Render(lineLabel(comment.Side, comment.StartLine, comment.Line)))
		}
		badges = append(badges, page.staleBadges(draft)...)
		lines = draftFrame(comment.Body, width, badges...)
	}
	if page.threadLines != nil {
		page.threadLines[key] = lines
	}
	return lines
}

func anchorLocation(path string, side domain.DiffSide, startLine, line int) string {
	sign := ""
	if side == domain.SideOld {
		sign = "-"
	}
	location := path + ":" + sign
	if startLine > 0 {
		location += strconv.Itoa(startLine) + "-"
	}
	return location + strconv.Itoa(line)
}

func draftLocation(comment domain.DraftComment) string {
	return anchorLocation(comment.Path, comment.Side, comment.StartLine, comment.Line)
}

// draftName names a draft for a notice: "draft on x.go:12", "draft reply
// to a general comment".
func draftName(comment domain.DraftComment) string {
	switch {
	case comment.ReplyTo != "":
		return "draft reply to " + replyLocation(comment)
	case comment.Line <= 0:
		return "general draft"
	}
	return "draft on " + draftLocation(comment)
}

// replyLocation names the discussion a reply answers.
func replyLocation(comment domain.DraftComment) string {
	if comment.Line <= 0 {
		return "a general comment"
	}
	return "the thread on " + anchorLocation(comment.Path, comment.Side, comment.StartLine, comment.Line)
}

// startReviewDraft opens the editor for an MR draft on the selection, or
// on the cursor's row.
func (chatModel *model) startReviewDraft() tea.Cmd {
	page := &chatModel.reviewPage
	if reason := page.draftRefusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	if page.commit != "" {
		chatModel.notice = "MR drafts only on All changes: the forge anchors them on the whole diff"
		return nil
	}
	return chatModel.startReviewComment(true)
}

// saveDraft saves the open editor's text on the forge as the MR draft it
// was opened for; the editor stays open until the forge answers.
func (chatModel *model) saveDraft(body string) tea.Cmd {
	page := &chatModel.reviewPage
	pending := page.selection.pending
	comment, err := pending.draftComment(body)
	if err != nil {
		chatModel.notice = "save draft: " + err.Error()
		return nil
	}
	if page.forgeBusy != "" {
		chatModel.notice = "wait: " + page.forgeBusy
		return nil
	}
	page.forgeBusy = "saving draft…"
	chatModel.inserting = false
	ctx, review, draft := chatModel.ctx, page.review, domain.ReviewDraft{ID: pending.draftID, Comment: comment}
	write := func() error { return review.SaveDraft(ctx, draft) }
	return tea.Batch(writeDraftCmd(ctx, review, false, draftName(comment), write), chatModel.startSpinner())
}

func draftErrorText(err error, page *reviewPage) string {
	if errors.Is(err, domain.ErrHeadMismatch) {
		return page.draftRefusal()
	}
	mergeRequest, _ := page.mergeRequest()
	return submitErrorText(err, mergeRequest)
}

func (chatModel *model) deleteDraft(draft domain.ReviewDraft) tea.Cmd {
	page := &chatModel.reviewPage
	switch {
	case page.submit != nil && page.submit.submitting:
		chatModel.notice = "the review is being submitted"
		return nil
	case page.forgeBusy != "":
		chatModel.notice = "wait: " + page.forgeBusy
		return nil
	}
	page.forgeBusy = "deleting draft…"
	ctx, review := chatModel.ctx, page.review
	write := func() error { return review.DeleteDraft(ctx, draft.ID) }
	return tea.Batch(writeDraftCmd(ctx, review, true, draftName(draft.Comment), write), chatModel.startSpinner())
}

// linesLocation is where a comment's lines are in All changes: the file
// and the first and last line as FileDiff.Lines counts them.
type linesLocation struct {
	file        domain.FileDiff
	first, last int
	// exact: the comment's line is in the diff; else last is the line of
	// its side nearest to it, and first is last.
	exact bool
}

// locateLines finds the side's lines startLine..line of path in All
// changes, an old-side path also among the renamed files' old paths;
// false when All changes has no such file.
func (page reviewPage) locateLines(path string, side domain.DiffSide, startLine, line int) (linesLocation, bool) {
	loaded, requested := page.diffs[""]
	if !requested || loaded.pending || loaded.err != nil {
		return linesLocation{}, false
	}
	number := func(diffLine domain.DiffLine) (int, bool) {
		if side == domain.SideOld {
			return diffLine.OldNo, diffLine.Kind != domain.LineAdded
		}
		return diffLine.NewNo, diffLine.Kind != domain.LineRemoved
	}
	index := func(lines []domain.DiffLine, wanted int) int {
		return slices.IndexFunc(lines, func(diffLine domain.DiffLine) bool {
			lineNumber, onSide := number(diffLine)
			return onSide && lineNumber == wanted
		})
	}
	for _, file := range loaded.diff.Files {
		if file.Path() != path && (side != domain.SideOld || file.OldPath != path) {
			continue
		}
		lines := file.Lines()
		location := linesLocation{file: file, first: -1, last: index(lines, line)}
		if location.last < 0 {
			location.last = nearestLine(lines, line, number)
			location.first = location.last
			return location, true
		}
		location.exact, location.first = true, location.last
		if startLine > 0 {
			if start := index(lines, startLine); start >= 0 && start < location.last {
				location.first = start
			}
		}
		return location, true
	}
	return linesLocation{}, false
}

// nearestLine is the index of the line whose number on the side is
// closest to wanted, the first line without any on the side; -1 for a
// file without lines.
func nearestLine(lines []domain.DiffLine, wanted int, number func(domain.DiffLine) (int, bool)) int {
	nearest, distance := -1, 0
	for index, diffLine := range lines {
		lineNumber, onSide := number(diffLine)
		if !onSide {
			continue
		}
		if gap := max(lineNumber-wanted, wanted-lineNumber); nearest < 0 || gap < distance {
			nearest, distance = index, gap
		}
	}
	if nearest < 0 && len(lines) > 0 {
		return 0
	}
	return nearest
}

// showLines shows All changes with the cursor on the file's lines
// from..to, counted as by FileDiff.Lines; it returns their first row.
func (page *reviewPage) showLines(file domain.FileDiff, from, to int) (int, bool) {
	diff := page.diffs[""].diff
	fileIndex := slices.IndexFunc(diff.Files, func(candidate domain.FileDiff) bool { return candidate.Path() == file.Path() })
	if fileIndex < 0 {
		return 0, false
	}
	rows := fileRows(diff, fileIndex)
	firstRow, lastRow := rowOfLine(rows, file, from), rowOfLine(rows, file, to)
	if firstRow < 0 || lastRow < 0 {
		return 0, false
	}
	page.commit, page.path, page.toFiles = "", file.Path(), false
	page.cursorFor = "\x00" + file.Path()
	page.cursor, page.diffFocused, page.tab = lastRow, true, reviewChangesTab
	entries := page.sidebarEntries()
	if position := slices.IndexFunc(entries, func(entry sidebarEntry) bool {
		return entry.kind == fileEntry && entry.fileIndex == fileIndex
	}); position >= 0 {
		page.sidebarRow = position
	}
	return firstRow, true
}

// rowOfLine is the row that shows the file's line at index flat, as
// FileDiff.Lines counts them; -1 when no row does.
func rowOfLine(rows []domain.DiffRow, file domain.FileDiff, flat int) int {
	starts := hunkStarts(file)
	for index, row := range rows {
		if row.Kind == domain.RowLine && starts[row.Hunk]+row.Line == flat {
			return index
		}
	}
	return -1
}

// openDraftEditor opens the editor for an MR draft on the file's lines
// from..to with text in it: draftID's text to edit, or a new draft's.
func (chatModel *model) openDraftEditor(file domain.FileDiff, from, to int, draftID, text string) tea.Cmd {
	page := &chatModel.reviewPage
	if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	firstRow, shown := page.showLines(file, from, to)
	if !shown {
		chatModel.notice = "the draft's lines are not in All changes"
		return nil
	}
	page.selection = reviewState{selecting: true, anchor: firstRow}
	pending := pendingComment{file: file, from: from, to: to, draft: true, draftID: draftID}
	if draftID != "" {
		pending.drafted, _ = pending.draftComment("")
	}
	cmd := chatModel.openComment(&page.selection, page.cursor, pending)
	chatModel.commentInput.SetValue(text)
	return cmd
}

// editDraft reopens a draft's text in the editor on its lines; a reply's
// under the cursor's row, which has its thread.
func (chatModel *model) editDraft(draft domain.ReviewDraft) tea.Cmd {
	page := &chatModel.reviewPage
	if draft.Comment.ReplyTo != "" {
		return chatModel.openReplyEditor(draft.Comment, draft.ID)
	}
	if reason := page.draftRefusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	comment := draft.Comment
	location, found := page.locateLines(comment.Path, comment.Side, comment.StartLine, comment.Line)
	if !found || !location.exact {
		chatModel.notice = "the draft's line is not in the diff any more: X deletes it"
		return nil
	}
	return chatModel.openDraftEditor(location.file, location.first, location.last, draft.ID, comment.Body)
}

// adoptAnswer opens the MR draft editor on the lines of the page's last
// comment to the agent, with the agent's answer to it.
func (chatModel *model) adoptAnswer() tea.Cmd {
	page := &chatModel.reviewPage
	asked := page.asked
	if asked == nil {
		chatModel.notice = "no comment to the agent from this page yet"
		return nil
	}
	if reason := page.draftRefusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	if asked.comment.Commits.Single {
		chatModel.notice = "the comment was on a commit: MR drafts only on All changes"
		return nil
	}
	answer := strings.TrimSpace(chatModel.transcript.answerTo(asked.comment))
	if answer == "" {
		chatModel.notice = "no answer from the agent yet"
		return nil
	}
	return chatModel.openDraftEditor(asked.file, asked.from, asked.to, "", answer)
}

// draftsSummary is the drafts' part of the merge request's header line.
func (chatModel model) draftsSummary() string {
	page := chatModel.reviewPage
	summary := ""
	switch count := len(page.drafts); {
	case page.draftsLoading:
		summary = dimStyle.Render(" · loading drafts…")
	case page.draftsErr != nil:
		summary = errorStyle.Render(" · drafts: " + page.draftsErr.Error())
	case count > 0:
		summary = warningStyle.Render(fmt.Sprintf(" · %d %s", count, plural(count, "draft", "drafts")))
	}
	if page.forgeBusy != "" {
		summary += dimStyle.Render(" · ") + chatModel.spinner.View() + dimStyle.Render(" "+page.forgeBusy)
	}
	return summary
}
