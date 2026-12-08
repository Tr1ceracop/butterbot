package tui

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// replyIndent sets a reply's frame off from the comment it answers.
const replyIndent = 2

// commentFrameMinWidth is the narrowest frame that still has room for a
// title; narrower ones draw the body without a frame.
const commentFrameMinWidth = 10

// commentFrame draws a comment in a rounded frame of width cells, like the
// prompt's: title in the top border, the markdown body inside a cell of
// padding.
func commentFrame(title, body string, width int, border lipgloss.Style) []string {
	inner := width - 4
	bodyLines := strings.Split(renderMarkdown(body, max(inner, 1)), "\n")
	if width < commentFrameMinWidth {
		lines := []string{fitLine(title, max(width, 1))}
		for _, bodyLine := range bodyLines {
			lines = append(lines, fitLine(bodyLine, max(width, 1)))
		}
		return lines
	}
	title = ansi.Truncate(title, width-6, "…")
	fill := width - 5 - ansi.StringWidth(title)
	lines := []string{border.Render("╭─ ") + title + border.Render(" "+strings.Repeat("─", fill)+"╮")}
	edge := border.Render("│")
	for _, bodyLine := range bodyLines {
		lines = append(lines, edge+" "+fitLine(bodyLine, inner)+" "+edge)
	}
	return append(lines, border.Render("╰"+strings.Repeat("─", width-2)+"╯"))
}

// commentTitle is a frame's title: the author, the time and the badges,
// each already styled.
func commentTitle(author string, createdAt time.Time, badges ...string) string {
	separator := dimStyle.Render(" · ")
	var parts []string
	if author != "" {
		parts = append(parts, lipgloss.NewStyle().Bold(true).Render(author))
	}
	if !createdAt.IsZero() {
		parts = append(parts, dimStyle.Render(createdAt.Local().Format("2006-01-02 15:04")))
	}
	for _, badge := range badges {
		if badge != "" {
			parts = append(parts, badge)
		}
	}
	return strings.Join(parts, separator)
}

// discussionFrames draws a discussion's comments in frames, each reply's
// stacked under the first and indented; badges go in the first's title.
func discussionFrames(comments []domain.ThreadComment, badges []string, width int) []string {
	var lines []string
	for index, comment := range comments {
		if index == 0 {
			lines = append(lines, commentFrame(commentTitle(comment.Author, comment.CreatedAt, badges...), comment.Body, width, commentBorderStyle)...)
			continue
		}
		margin := strings.Repeat(" ", replyIndent)
		for _, line := range commentFrame(commentTitle(comment.Author, comment.CreatedAt), comment.Body, max(width-replyIndent, 1), commentBorderStyle) {
			lines = append(lines, margin+line)
		}
	}
	return lines
}

// draftFrame draws one of the user's drafts, in the warning colour.
func draftFrame(body string, width int, badges ...string) []string {
	title := commentTitle("", time.Time{}, append([]string{warningStyle.Bold(true).Render("✎ draft")}, badges...)...)
	return commentFrame(title, body, width, warningStyle)
}

// draftReplyFrame draws one of the user's draft replies, indented like the
// replies of the discussion it ends.
func draftReplyFrame(body string, width int, badges ...string) []string {
	title := commentTitle("", time.Time{}, append([]string{warningStyle.Bold(true).Render("✎ draft reply")}, badges...)...)
	margin := strings.Repeat(" ", replyIndent)
	var lines []string
	for _, line := range commentFrame(title, body, max(width-replyIndent, 1), warningStyle) {
		lines = append(lines, margin+line)
	}
	return lines
}
