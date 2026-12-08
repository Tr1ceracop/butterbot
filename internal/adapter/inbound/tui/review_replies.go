package tui

import (
	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// reviewResolvedMsg is the forge's answer to a thread resolved or
// unresolved, with the discussions as it lists them after.
type reviewResolvedMsg struct {
	review     port.BranchReview
	resolved   bool
	err        error
	threads    []domain.Thread
	threadsErr error
	general    []domain.GeneralComment
	generalErr error
}

// replyDrafts are the draft replies by the discussion they answer, oldest
// first, of the discussions the page has.
func (page reviewPage) replyDrafts() map[string][]domain.ReviewDraft {
	replies := map[string][]domain.ReviewDraft{}
	for _, draft := range page.drafts {
		if page.placedReply(draft) {
			replies[draft.Comment.ReplyTo] = append(replies[draft.Comment.ReplyTo], draft)
		}
	}
	return replies
}

// placedReply tells a draft reply to a discussion the page has, which
// shows at its end; a reply to one the forge no longer lists shows alone.
func (page reviewPage) placedReply(draft domain.ReviewDraft) bool {
	target := draft.Comment.ReplyTo
	if target == "" {
		return false
	}
	for _, thread := range page.threads {
		if thread.ID == target {
			return true
		}
	}
	for _, general := range page.general {
		if general.ID == target {
			return true
		}
	}
	return false
}

func (page reviewPage) replyFrames(discussionID string, width int) []string {
	var lines []string
	for _, draft := range page.replyDrafts()[discussionID] {
		lines = append(lines, draftReplyFrame(draft.Comment.Body, width, page.staleBadges(draft)...)...)
	}
	return lines
}

// overviewDraft is the draft E and X work on: the entry's own, or the
// latest reply to the entry's discussion.
func (page reviewPage) overviewDraft(item overviewItem) (domain.ReviewDraft, bool) {
	if item.draft != nil {
		return *item.draft, true
	}
	replies := page.replyDrafts()[item.discussionID()]
	if len(replies) == 0 {
		return domain.ReviewDraft{}, false
	}
	return replies[len(replies)-1], true
}

// resolution is whether the item's discussion can be resolved and is.
func (item overviewItem) resolution() (bool, bool) {
	switch {
	case item.thread != nil:
		return item.thread.Resolvable, item.thread.Resolved
	case item.general != nil:
		return item.general.Resolvable, item.general.Resolved
	}
	return false, false
}

// replyRefusal says why no reply can be drafted now, "" when one can. A
// reply is anchored by its thread, so the checkout does not matter.
func (page reviewPage) replyRefusal() string {
	_, err := page.review.MergeRequest()
	switch {
	case err != nil:
		return page.noMergeRequestReason(err)
	case page.submit != nil && page.submit.submitting:
		return "the review is being submitted"
	case page.forgeBusy != "":
		return "wait: " + page.forgeBusy
	}
	return ""
}

// replyInOverview opens the editor for a draft reply below the selected
// discussion's detail.
func (chatModel *model) replyInOverview(item overviewItem) tea.Cmd {
	page := &chatModel.reviewPage
	var reply domain.DraftComment
	switch {
	case item.thread != nil && item.thread.NoReplies:
		chatModel.notice = noRepliesNotice(*item.thread)
		return nil
	case item.thread != nil:
		reply = item.thread.Reply("")
	case item.general != nil && !item.general.Replyable:
		chatModel.notice = "the forge has no replies to comments not on a line"
		return nil
	case item.general != nil:
		reply = item.general.Reply("")
	default:
		chatModel.notice = "R replies to a thread or a general comment"
		return nil
	}
	if reason := page.replyRefusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	page.selection = reviewState{composing: true, pending: pendingComment{draft: true, drafted: reply}}
	chatModel.commentInput.Reset()
	chatModel.commentInput.Placeholder = commentPlaceholder
	chatModel.inserting = true
	return chatModel.commentInput.Focus()
}

// cursorThreads are the shown threads on the cursor's row.
func (page reviewPage) cursorThreads() []domain.Thread {
	rows, file := page.shownRows()
	if page.cursor < 0 || page.cursor >= len(rows) {
		return nil
	}
	return rowAnchored(page.anchoredThreads(), file, rows[page.cursor])
}

// cursorThread is the thread R and z work on in Changes: the cursor row's
// first open one, else its first.
func (page reviewPage) cursorThread() (domain.Thread, bool) {
	threads := page.cursorThreads()
	if len(threads) == 0 {
		return domain.Thread{}, false
	}
	for _, thread := range threads {
		if !thread.Resolved {
			return thread, true
		}
	}
	return threads[0], true
}

func (chatModel *model) replyOnCursor() tea.Cmd {
	thread, found := chatModel.reviewPage.cursorThread()
	switch {
	case !found:
		chatModel.notice = "no thread on this line"
		return nil
	case thread.NoReplies:
		chatModel.notice = noRepliesNotice(thread)
		return nil
	}
	return chatModel.openReplyEditor(thread.Reply(""), "")
}

func noRepliesNotice(thread domain.Thread) string {
	if thread.Outdated {
		return domain.ErrOutdatedReply.Error()
	}
	return "the forge takes no reply to this thread from butterbot"
}

// openReplyEditor opens the editor below the cursor's row for a reply, a
// new one or draftID's.
func (chatModel *model) openReplyEditor(reply domain.DraftComment, draftID string) tea.Cmd {
	page := &chatModel.reviewPage
	if reason := page.replyRefusal(); reason != "" {
		chatModel.notice = reason
		return nil
	}
	rows, file := page.shownRows()
	if len(rows) == 0 {
		return nil
	}
	if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	pending := pendingComment{file: file, draft: true, draftID: draftID, drafted: reply}
	cmd := chatModel.openComment(&page.selection, page.cursor, pending)
	chatModel.commentInput.SetValue(reply.Body)
	return cmd
}

func (chatModel *model) toggleOverviewResolved(item overviewItem) tea.Cmd {
	resolvable, resolved := item.resolution()
	if item.discussionID() == "" {
		chatModel.notice = "z resolves a thread or a general comment"
		return nil
	}
	if !resolvable {
		chatModel.notice = "the forge does not resolve this discussion"
		return nil
	}
	return chatModel.setResolved(item.discussionID(), !resolved)
}

func (chatModel *model) toggleCursorResolved() tea.Cmd {
	thread, found := chatModel.reviewPage.cursorThread()
	switch {
	case !found:
		chatModel.notice = "no thread on this line"
		return nil
	case !thread.Resolvable:
		chatModel.notice = "the forge does not resolve this thread"
		return nil
	}
	return chatModel.setResolved(thread.ID, !thread.Resolved)
}

// setResolved resolves or unresolves the discussion on the forge at once,
// then reads the discussions again.
func (chatModel *model) setResolved(discussionID string, resolved bool) tea.Cmd {
	page := &chatModel.reviewPage
	switch {
	case page.submit != nil && page.submit.submitting:
		chatModel.notice = "the review is being submitted"
		return nil
	case page.forgeBusy != "":
		chatModel.notice = "wait: " + page.forgeBusy
		return nil
	}
	page.forgeBusy = "unresolving thread…"
	if resolved {
		page.forgeBusy = "resolving thread…"
	}
	ctx, review := chatModel.ctx, page.review
	resolve := func() tea.Msg {
		msg := reviewResolvedMsg{review: review, resolved: resolved, err: review.SetResolved(ctx, discussionID, resolved)}
		if msg.err == nil {
			msg.threads, msg.threadsErr = review.Threads(ctx)
			msg.general, msg.generalErr = review.GeneralComments(ctx)
		}
		return msg
	}
	return tea.Batch(resolve, chatModel.startSpinner())
}

func (chatModel *model) reviewResolved(msg reviewResolvedMsg) {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return
	}
	page.forgeBusy = ""
	if msg.err != nil {
		action := "unresolve: "
		if msg.resolved {
			action = "resolve: "
		}
		mergeRequest, _ := page.mergeRequest()
		chatModel.notice = action + submitErrorText(msg.err, mergeRequest)
		return
	}
	page.threads, page.threadsErr = msg.threads, msg.threadsErr
	page.general, page.generalErr = msg.general, msg.generalErr
	page.forgetRendered()
	chatModel.syncReview()
	chatModel.notice = "thread unresolved"
	if msg.resolved {
		chatModel.notice = "thread resolved"
	}
}
