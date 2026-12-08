package tui

import "git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"

// splitRow is a row of the side-by-side layout. Its cells index the file's
// unified rows, so a cell is a DiffLine as in the unified layout; -1 is an
// empty cell. A context line fills both cells. full spans both columns,
// e.g. a hunk header, and is -1 on rows of cells.
type splitRow struct {
	left  int
	right int
	full  int
}

// cell is the unified row the cursor takes on this row, in the column it
// keeps to when that has one.
func (row splitRow) cell(right bool) int {
	switch {
	case row.full >= 0:
		return row.full
	case right && row.right >= 0, row.left < 0:
		return row.right
	}
	return row.left
}

// splitRows lays a file's unified rows out side by side: per hunk, each
// run of removed lines pairs up with the run of added lines after it, the
// old lines on the left, the new ones on the right. A "\ No newline" row
// stays in the column of the line it marks.
func splitRows(rows []domain.DiffRow, file domain.FileDiff) []splitRow {
	var split []splitRow
	var removed, added []int
	flush := func() {
		for index := range max(len(removed), len(added)) {
			row := splitRow{left: -1, right: -1, full: -1}
			if index < len(removed) {
				row.left = removed[index]
			}
			if index < len(added) {
				row.right = added[index]
			}
			split = append(split, row)
		}
		removed, added = nil, nil
	}
	for index, row := range rows {
		switch row.Kind {
		case domain.RowLine, domain.RowNoNewline:
			switch file.Hunks[row.Hunk].Lines[row.Line].Kind {
			case domain.LineRemoved:
				if len(added) > 0 {
					flush()
				}
				removed = append(removed, index)
			case domain.LineAdded:
				added = append(added, index)
			default:
				flush()
				split = append(split, splitRow{left: index, right: index, full: -1})
			}
		default:
			flush()
			split = append(split, splitRow{left: -1, right: -1, full: index})
		}
	}
	flush()
	return split
}

// splitPosition is the layout row that holds the unified row; 0 when none does.
func splitPosition(split []splitRow, unifiedRow int) int {
	for position, row := range split {
		if row.left == unifiedRow || row.right == unifiedRow || row.full == unifiedRow {
			return position
		}
	}
	return 0
}
