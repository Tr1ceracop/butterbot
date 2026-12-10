package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// commentEditorHeight is the editor's title line and its framed text area.
const commentEditorHeight = 1 + commentInputHeight + 2

const commentInputHeight = 3

// reviewState is a line selection in a diff and the comment on it, in the
// Changes tab or on the review page. Both share the model's commentInput.
type reviewState struct {
	selecting bool
	anchor    int
	composing bool
	pending   pendingComment
}

// pendingComment fixes what the open editor comments on, so a reload of
// the diff underneath cannot move it.
type pendingComment struct {
	file     domain.FileDiff
	turn     int
	snapshot string
	commits  domain.CommitRange
	from, to int
	// agent is the subagent whose edits the comment is on.
	agent string
	// draft saves the comment as a merge request draft instead of sending
	// it to the agent; draftID is the draft it edits, drafted that draft's
	// comment, whose lines stay, or a new reply's (drafted.ReplyTo).
	draft   bool
	draftID string
	drafted domain.DraftComment
	// threadID is the thread with the agent a reply goes to.
	threadID string
}

// draftComment is the MR draft the editor saves: the edited draft's or
// the reply's with the new body, or one on the lines from..to of file.
func (pending pendingComment) draftComment(body string) (domain.DraftComment, error) {
	if pending.drafted.ReplyTo != "" || pending.draftID != "" && pending.drafted.Line > 0 {
		comment := pending.drafted
		comment.Body = body
		return comment, nil
	}
	lines := pending.file.Lines()
	if pending.from < 0 || pending.to < pending.from || pending.to >= len(lines) {
		return domain.DraftComment{}, domain.ErrInvalidSelection
	}
	return domain.NewDraftComment(pending.file.Path(), lines[pending.from:pending.to+1], body)
}

func (pending pendingComment) comment(body string) (domain.ReviewComment, error) {
	comment, err := domain.NewReviewComment(pending.file, pending.turn, pending.snapshot, pending.from, pending.to, body)
	comment.Commits = pending.commits
	return comment, err
}

// lineMark identifies a commented diff line across reloads, scopes and
// review ranges.
type lineMark struct {
	repo    string
	path    string
	removed bool
	number  int
	text    string
}

func markOf(repo, path string, line domain.DiffLine) lineMark {
	if line.Kind == domain.LineRemoved {
		return lineMark{repo: repo, path: path, removed: true, number: line.OldNo, text: line.Text}
	}
	return lineMark{repo: repo, path: path, number: line.NewNo, text: line.Text}
}

func (chatModel *model) markComments(comments []domain.ReviewComment) {
	for _, comment := range comments {
		mark := agentLineMark
		if len(comment.Excerpt) > 1 {
			mark = agentRangeMark
		}
		for _, line := range comment.Excerpt {
			chatModel.commented[markOf(comment.Repo, comment.Path, line)] = max(chatModel.commented[markOf(comment.Repo, comment.Path, line)], mark)
		}
	}
}

func (review reviewState) active() bool {
	return review.selecting || review.composing
}

// rangeOf is the selected rows, or the cursor's row without a selection.
func (review reviewState) rangeOf(cursor int) (int, int) {
	if !review.selecting {
		return cursor, cursor
	}
	return min(review.anchor, cursor), max(review.anchor, cursor)
}

// keepInView limits an offset while composing, so the selection's first
// row and the editor drawn below its last, at row to, stay on screen.
func (review reviewState) keepInView(offset, from, to, rowsHeight int) int {
	if !review.composing {
		return offset
	}
	offset = min(offset, from)
	return max(offset, to-rowsHeight+1)
}

func newCommentInput() textarea.Model {
	input := textarea.New()
	input.Placeholder = commentPlaceholder
	input.ShowLineNumbers = false
	input.Prompt = ""
	input.CharLimit = 0
	input.SetHeight(commentInputHeight)
	input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("enter"))
	inputStyles := input.Styles()
	inputStyles.Focused.CursorLine = lipgloss.NewStyle()
	input.SetStyles(inputStyles)
	return input
}

// commentSelection is the selection the comment editor works on: the
// review page's while it is open, else the Changes tab's.
func (chatModel *model) commentSelection() *reviewState {
	if chatModel.reviewPage.open {
		return &chatModel.reviewPage.selection
	}
	return &chatModel.diffPane.review
}

// openComment opens the editor in insert mode on selection, which starts
// at the cursor if nothing is selected.
func (chatModel *model) openComment(selection *reviewState, cursor int, pending pendingComment) tea.Cmd {
	if !selection.selecting {
		selection.selecting, selection.anchor = true, cursor
	}
	selection.composing = true
	selection.pending = pending
	chatModel.commentInput.Reset()
	chatModel.commentInput.Placeholder = commentPlaceholder
	chatModel.inserting = true
	return chatModel.commentInput.Focus()
}

// dropComment ends a selection and the comment on it.
func (chatModel *model) dropComment(selection *reviewState) {
	if selection.composing {
		chatModel.inserting = false
	}
	*selection = reviewState{}
	chatModel.commentInput.Reset()
	chatModel.commentInput.Blur()
}

// handleCommentKey edits the comment like the input: it opens in insert
// mode; in normal mode enter sends it and esc drops it.
func (chatModel *model) handleCommentKey(msg tea.KeyPressMsg) tea.Cmd {
	selection := chatModel.commentSelection()
	keystroke := msg.String()
	if chatModel.inserting {
		if keystroke == "esc" {
			chatModel.inserting = false
			return nil
		}
		var cmd tea.Cmd
		chatModel.commentInput, cmd = chatModel.commentInput.Update(msg)
		return cmd
	}
	switch keystroke {
	case "esc":
		selection.composing = false
		chatModel.commentInput.Blur()
		return nil
	case "enter":
		body := strings.TrimSpace(chatModel.commentInput.Value())
		if body != "" {
			return chatModel.sendComment(body)
		}
		return nil
	case ":":
		return chatModel.openCommandLine()
	}
	if _, insert := editNormal(&chatModel.commentInput, &chatModel.pendingKey, keystroke); insert {
		chatModel.inserting = true
	}
	return nil
}

func (chatModel *model) sendComment(body string) tea.Cmd {
	selection := chatModel.commentSelection()
	pending := selection.pending
	if pending.draft {
		return chatModel.saveDraft(body)
	}
	if pending.threadID != "" {
		return chatModel.sendThreadReply(body)
	}
	// Comments always go to the main agent, which has to know whose edit
	// they are about, and the ID to message that subagent.
	if call := chatModel.transcript.agentCall(pending.agent); call != nil {
		subagent := fmt.Sprintf("%q", agentName(call))
		if agentID := chatModel.transcript.agentIDs[pending.agent]; agentID != "" {
			subagent += fmt.Sprintf(" (agent ID %s)", agentID)
		}
		// The path in a comment is relative to the repo; the agent has to
		// look for it in the worktree, not the workspace.
		if worktree, known := chatModel.transcript.worktrees.Of(pending.agent); known {
			subagent += fmt.Sprintf(" in its worktree %s (branch %s), not merged into the workspace", worktree.Path, worktree.Branch)
		}
		body = fmt.Sprintf("On the edit of your subagent %s: %s", subagent, body)
	}
	comment, err := pending.comment(body)
	if err == nil {
		err = chatModel.chat.SendReview(chatModel.ctx, []domain.ReviewComment{comment}, "")
	}
	if err != nil {
		chatModel.notice = "comment: " + err.Error()
		return nil
	}
	chatModel.awaitingTurn = true
	chatModel.markComments([]domain.ReviewComment{comment})
	chatModel.unlogged = append(chatModel.unlogged, comment)
	chatModel.dropComment(selection)
	chatModel.notice = "comment sent"
	return nil
}

// commentEditorLines is the open editor, indented to the diff's text.
func (chatModel *model) commentEditorLines(width int) []string {
	pending := chatModel.commentSelection().pending
	title := "comment on " + pending.file.Repo + "/" + pending.file.Path()
	if pending.draft {
		title = "MR draft on " + pending.file.Path()
		if comment, err := pending.draftComment(""); err == nil {
			title = "MR draft on " + draftLocation(comment)
		}
		if pending.drafted.ReplyTo != "" {
			title = "MR draft reply to " + replyLocation(pending.drafted)
		}
		if pending.draftID != "" {
			title = "edit " + title
		}
	} else if pending.threadID != "" {
		title = "reply to " + pending.threadID
	} else if comment, err := pending.comment(""); err == nil {
		newLines, removedLines := comment.LineRanges()
		if newLines != "" {
			title += ":" + newLines
		} else if removedLines != "" {
			title += ":-" + removedLines
		}
	}
	indent := strings.Repeat(" ", diffGutterWidth)
	editorWidth := max(width-diffGutterWidth, inputFrameWidth+1)
	titleStyle := cardTitleStyle
	if pending.draft {
		titleStyle = warningStyle.Bold(true)
	}
	lines := []string{indent + titleStyle.Render(truncate(title, editorWidth))}
	box := inputBoxStyle.Width(editorWidth).Render(chatModel.commentInput.View())
	for line := range strings.SplitSeq(box, "\n") {
		lines = append(lines, indent+line)
	}
	return lines
}
