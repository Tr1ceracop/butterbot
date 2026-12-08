package tui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// editReviewFile opens the shown file of Changes as it is in the repo's
// worktree; with the lines in focus, at the cursor's line on the new side.
func (chatModel *model) editReviewFile() tea.Cmd {
	page := &chatModel.reviewPage
	diff, fileIndex, known := page.shownFile()
	if !known {
		return nil
	}
	file := diff.Files[fileIndex]
	line := 0
	if rows := fileRows(diff, fileIndex); page.diffFocused && page.cursor >= 0 && page.cursor < len(rows) {
		line = newLineAt(file, rows[page.cursor])
	}
	return chatModel.openReviewFile(file.Path(), line)
}

// editOverviewFile opens the file of the selected comment at its line. An
// old-side line opens at the nearest line of the new side in All changes.
func (chatModel *model) editOverviewFile(item overviewItem) tea.Cmd {
	page := &chatModel.reviewPage
	path, side, startLine, line, onLine := item.anchor()
	if !onLine {
		chatModel.notice = "e opens the file of a comment on a line"
		return nil
	}
	if side == domain.SideNew {
		return chatModel.openReviewFile(path, line)
	}
	newLine := 0
	if location, found := page.locateLines(path, side, startLine, line); found && location.last >= 0 {
		path, newLine = location.file.Path(), newLineOfIndex(location.file, location.last)
	}
	return chatModel.openReviewFile(path, newLine)
}

// openReviewFile edits the repo's file at path, at line when above 0.
func (chatModel *model) openReviewFile(path string, line int) tea.Cmd {
	fullPath := filepath.Join(chatModel.reviewPage.history().Repo.Path, filepath.FromSlash(path))
	// An editor would make a new file of a deleted one.
	if _, err := os.Stat(fullPath); errors.Is(err, fs.ErrNotExist) {
		chatModel.notice = path + " no longer exists"
		return nil
	}
	return chatModel.editor(fullPath, line, func(err error) tea.Msg { return fileEditedMsg{err: err} })
}

// newLineOfIndex is the new-side line of the file's line at index flat, as
// FileDiff.Lines counts them; see newLineAt.
func newLineOfIndex(file domain.FileDiff, flat int) int {
	for hunkIndex, hunk := range file.Hunks {
		if flat < len(hunk.Lines) {
			return newLineAt(file, domain.DiffRow{Kind: domain.RowLine, Hunk: hunkIndex, Line: flat})
		}
		flat -= len(hunk.Lines)
	}
	return 0
}
