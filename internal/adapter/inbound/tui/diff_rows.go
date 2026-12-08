package tui

import (
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// diffGutter is the cell in front of a diff row: the selection's bar, the
// cursor, or blank.
func diffGutter(selected, cursor bool) string {
	switch {
	case selected:
		return warningStyle.Render("┃")
	case cursor:
		return lipgloss.NewStyle().Bold(true).Render("›")
	}
	return " "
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
