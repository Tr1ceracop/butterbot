package tui

import (
	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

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

// endSelection drops the Changes tab's selection and comment; requestDiff
// then catches up on a reload it held back.
func (chatModel *model) endSelection() {
	chatModel.dropComment(&chatModel.diffPane.review)
}

// lineSpan maps rows from..to to the file's lines as FileDiff.Lines counts
// them. Hunk headers count only when nothing else is selected: then they
// stand for their whole hunks.
func lineSpan(rows []domain.DiffRow, file domain.FileDiff, from, to int) (int, int, bool) {
	starts := hunkStarts(file)
	first, last := -1, -1
	include := func(start, end int) {
		if first < 0 || start < first {
			first = start
		}
		last = max(last, end)
	}
	for _, row := range rows[from : to+1] {
		if row.Kind == domain.RowLine || row.Kind == domain.RowNoNewline {
			flat := starts[row.Hunk] + row.Line
			include(flat, flat)
		}
	}
	if first >= 0 {
		return first, last, true
	}
	for _, row := range rows[from : to+1] {
		if row.Kind == domain.RowHunkHeader && len(file.Hunks[row.Hunk].Lines) > 0 {
			start := starts[row.Hunk]
			include(start, start+len(file.Hunks[row.Hunk].Lines)-1)
		}
	}
	return first, last, first >= 0
}

// hunkStarts is the index of each hunk's first line as FileDiff.Lines counts them.
func hunkStarts(file domain.FileDiff) []int {
	starts := make([]int, len(file.Hunks))
	lineCount := 0
	for index, hunk := range file.Hunks {
		starts[index] = lineCount
		lineCount += len(hunk.Lines)
	}
	return starts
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
	state.linesFocused = true
	pending := pendingComment{file: file, turn: chatModel.shownTurn(), snapshot: diff.Snapshot, from: first, to: last, agent: chatModel.agent}
	return chatModel.openComment(&state.review, state.cursor, pending)
}
