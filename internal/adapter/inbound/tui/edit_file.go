package tui

import (
	"errors"
	"io/fs"
	"os"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type fileEditedMsg struct {
	err error
}

// editSelectedFile opens the selected file as it is on disk now, which may
// differ from the shown scope's end; with the lines in focus, at the
// cursor's line as of the scope's end.
func (chatModel *model) editSelectedFile() tea.Cmd {
	diff, fileIndex, known := chatModel.selectedFile()
	if !known {
		return nil
	}
	file := diff.Files[fileIndex]
	target := port.DiffTarget{Repo: file.Repo, Path: file.Path()}
	path, err := chatModel.chat.FilePath(chatModel.shownScope(), target)
	if err != nil {
		chatModel.notice = "editor: " + err.Error()
		return nil
	}
	// An editor would make a new file of a deleted one.
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		chatModel.notice = file.Path() + " no longer exists"
		return nil
	}
	line := 0
	if rows := fileRows(diff, fileIndex); chatModel.diffPane.linesFocused && chatModel.diffPane.cursor < len(rows) {
		line = newLineAt(file, rows[chatModel.diffPane.cursor])
	}
	return chatModel.editor(path, line, func(err error) tea.Msg { return fileEditedMsg{err: err} })
}

// newLineAt is the row's line in the file's new version: a removed line's
// is where it was, before the next line kept; 0 for a file header.
func newLineAt(file domain.FileDiff, row domain.DiffRow) int {
	if row.Kind == domain.RowFileHeader {
		return 0
	}
	hunk := file.Hunks[row.Hunk]
	if row.Kind == domain.RowLine || row.Kind == domain.RowNoNewline {
		for _, diffLine := range hunk.Lines[row.Line:] {
			if diffLine.NewNo > 0 {
				return diffLine.NewNo
			}
		}
		return max(hunk.NewStart+hunk.NewLines, 1)
	}
	return max(hunk.NewStart, 1)
}

func (chatModel *model) fileEdited(msg fileEditedMsg) {
	if msg.err != nil {
		chatModel.notice = "editor: " + msg.err.Error()
	}
	chatModel.reloadDiff()
}
