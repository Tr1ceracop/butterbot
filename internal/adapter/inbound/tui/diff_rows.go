package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// diffGutter is the cell in front of a diff row: the selection's bar, or
// blank.
func diffGutter(selected bool) string {
	if selected {
		return warningStyle.Render("┃")
	}
	return " "
}

// highlightCursor sets the cursor's row off with the header's background,
// kept across the row's own colour resets.
func highlightCursor(text string, width int) string {
	text = sgrParameters.ReplaceAllStringFunc(text, func(sequence string) string {
		if changesBackground(sgrParameters.FindStringSubmatch(sequence)[1]) {
			return sequence + cursorBackground
		}
		return sequence
	})
	if missing := width - ansi.StringWidth(text); missing > 0 {
		text += strings.Repeat(" ", missing)
	}
	return cursorBackground + text + "\x1b[49m"
}

// changesBackground tells whether an SGR sequence sets or resets the
// background, which the cursor's then has to be put back over.
func changesBackground(parameters string) bool {
	if resetsBackground(parameters) {
		return true
	}
	fields := strings.Split(parameters, ";")
	for index := 0; index < len(fields); index++ {
		field := fields[index]
		switch {
		case field == "48" || strings.HasPrefix(field, "48:"):
			return true
		case field == "38" || field == "58":
			if index+1 < len(fields) && fields[index+1] == "5" {
				index += 2
			} else if index+1 < len(fields) && fields[index+1] == "2" {
				index += 4
			}
		case len(field) == 2 && field[0] == '4' && field[1] >= '0' && field[1] <= '7',
			len(field) == 3 && strings.HasPrefix(field, "10") && field[2] >= '0' && field[2] <= '7':
			return true
		}
	}
	return false
}

// commentMark is how a diff line was commented on; a higher one wins the
// line's marker cell.
type commentMark int

const (
	unmarked commentMark = iota
	// agentLineMark: a comment to the agent on this line alone.
	agentLineMark
	// agentRangeMark: a comment to the agent on several lines.
	agentRangeMark
	threadMark
	draftMark
)

// commentMarker marks a row whose line was commented on: ● for a comment to
// the agent on one line, a bar over each line of the others, so a range
// shows as one.
func (chatModel model) commentMarker(file domain.FileDiff, row domain.DiffRow) string {
	if row.Kind != domain.RowLine {
		return " "
	}
	return renderMark(chatModel.commented[markOf(file.Repo, file.Path(), file.Hunks[row.Hunk].Lines[row.Line])])
}

func renderMark(mark commentMark) string {
	switch mark {
	case agentLineMark:
		return cardTitleStyle.Render("●")
	case agentRangeMark:
		return cardTitleStyle.Render("▐")
	case threadMark:
		return toolStyle.Render("▐")
	case draftMark:
		return warningStyle.Render("▐")
	}
	return " "
}

// rowText is the row as the host coloured it, else the plain row.
func rowText(row domain.DiffRow) string {
	if row.Colored == "" {
		return row.Plain
	}
	return row.Colored
}
