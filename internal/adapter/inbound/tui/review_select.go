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

// reviewState is a line selection in the Changes tab and the comment on it.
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
	from, to int
	// agent is the subagent whose edits the comment is on.
	agent string
}

// lineMark identifies a commented diff line across reloads and scopes.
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

func newCommentInput() textarea.Model {
	input := textarea.New()
	input.Placeholder = "Comment on the selected lines…"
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

func (chatModel *model) markComments(comments []domain.ReviewComment) {
	for _, comment := range comments {
		for _, line := range comment.Excerpt {
			chatModel.commented[markOf(comment.Repo, comment.Path, line)] = true
		}
	}
}

func (chatModel *model) toggleSelection() {
	state := &chatModel.diffPane
	if state.review.selecting {
		chatModel.endSelection()
		return
	}
	if len(chatModel.shownRows()) == 0 {
		return
	}
	state.linesFocused = true
	state.review.selecting, state.review.anchor = true, state.cursor
}

// endSelection drops selection and comment; requestDiff then catches up
// on a reload it held back.
func (chatModel *model) endSelection() {
	if chatModel.diffPane.review.composing {
		chatModel.inserting = false
	}
	chatModel.diffPane.review = reviewState{}
	chatModel.commentInput.Reset()
	chatModel.commentInput.Blur()
}

// lineSpan maps rows from..to to the file's lines as FileDiff.Lines counts
// them. Hunk headers count only when nothing else is selected: then they
// stand for their whole hunks.
func lineSpan(rows []domain.DiffRow, file domain.FileDiff, from, to int) (int, int, bool) {
	hunkStarts := make([]int, len(file.Hunks))
	lineCount := 0
	for index, hunk := range file.Hunks {
		hunkStarts[index] = lineCount
		lineCount += len(hunk.Lines)
	}
	first, last := -1, -1
	include := func(start, end int) {
		if first < 0 || start < first {
			first = start
		}
		last = max(last, end)
	}
	for _, row := range rows[from : to+1] {
		if row.Kind == domain.RowLine || row.Kind == domain.RowNoNewline {
			flat := hunkStarts[row.Hunk] + row.Line
			include(flat, flat)
		}
	}
	if first >= 0 {
		return first, last, true
	}
	for _, row := range rows[from : to+1] {
		if row.Kind == domain.RowHunkHeader && len(file.Hunks[row.Hunk].Lines) > 0 {
			start := hunkStarts[row.Hunk]
			include(start, start+len(file.Hunks[row.Hunk].Lines)-1)
		}
	}
	return first, last, first >= 0
}

// startComment opens the editor on the selection, or on the cursor's row.
func (chatModel *model) startComment() tea.Cmd {
	if chatModel.stopped {
		chatModel.notice = "the agent stopped: comments cannot be sent"
		return nil
	}
	diff, fileIndex, known := chatModel.selectedFile()
	if !known {
		return nil
	}
	state := &chatModel.diffPane
	rows := fileRows(diff, fileIndex)
	if len(rows) == 0 {
		return nil
	}
	from, to := state.review.rangeOf(state.cursor)
	file := diff.Files[fileIndex]
	first, last, found := lineSpan(rows, file, from, to)
	if !found {
		chatModel.notice = "nothing to comment on: select diff lines"
		return nil
	}
	if !state.review.selecting {
		state.review.selecting, state.review.anchor = true, state.cursor
	}
	state.linesFocused = true
	state.review.composing = true
	state.review.pending = pendingComment{file: file, turn: chatModel.shownTurn(), snapshot: diff.Snapshot, from: first, to: last, agent: chatModel.agent}
	chatModel.commentInput.Reset()
	chatModel.inserting = true
	return chatModel.commentInput.Focus()
}

// handleCommentKey edits the comment like the input: it opens in insert
// mode; in normal mode enter sends it and esc drops it.
func (chatModel *model) handleCommentKey(msg tea.KeyPressMsg) tea.Cmd {
	review := &chatModel.diffPane.review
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
		review.composing = false
		chatModel.commentInput.Blur()
		return nil
	case "enter":
		body := strings.TrimSpace(chatModel.commentInput.Value())
		if body != "" {
			chatModel.sendComment(body)
		}
		return nil
	case ":":
		chatModel.openCommandLine()
		return nil
	}
	if _, insert := editNormal(&chatModel.commentInput, &chatModel.pendingKey, keystroke); insert {
		chatModel.inserting = true
	}
	return nil
}

func (chatModel *model) sendComment(body string) {
	pending := chatModel.diffPane.review.pending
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
	comment, err := domain.NewReviewComment(pending.file, pending.turn, pending.snapshot, pending.from, pending.to, body)
	if err == nil {
		err = chatModel.chat.SendReview(chatModel.ctx, []domain.ReviewComment{comment}, "")
	}
	if err != nil {
		chatModel.notice = "comment: " + err.Error()
		return
	}
	chatModel.awaitingTurn = true
	chatModel.markComments([]domain.ReviewComment{comment})
	chatModel.endSelection()
	chatModel.notice = "comment sent"
}

func (chatModel model) commentEditorLines(width int) []string {
	pending := chatModel.diffPane.review.pending
	location := pending.file.Repo + "/" + pending.file.Path()
	if comment, err := domain.NewReviewComment(pending.file, pending.turn, pending.snapshot, pending.from, pending.to, ""); err == nil {
		newLines, removedLines := comment.LineRanges()
		if newLines != "" {
			location += ":" + newLines
		} else if removedLines != "" {
			location += ":-" + removedLines
		}
	}
	indent := strings.Repeat(" ", diffGutterWidth)
	editorWidth := max(width-diffGutterWidth, inputFrameWidth+1)
	lines := []string{indent + cardTitleStyle.Render(truncate("comment on "+location, editorWidth))}
	box := inputBoxStyle.Width(editorWidth).Render(chatModel.commentInput.View())
	for line := range strings.SplitSeq(box, "\n") {
		lines = append(lines, indent+line)
	}
	return lines
}

// keepCommentInView limits a diff offset while composing, so the
// selection's last row and the editor drawn below it stay on screen.
func (state changesState) keepCommentInView(offset, rowsHeight int) int {
	if !state.review.composing {
		return offset
	}
	from, to := state.review.rangeOf(state.cursor)
	offset = min(offset, from)
	return max(offset, to-rowsHeight+1)
}
