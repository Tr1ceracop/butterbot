package tui

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var (
	// delta writes OSC 8 links around file names and line numbers, and
	// "erase to end of line" after coloured rows; in a pane both would reach
	// beyond its column.
	hyperlinkPattern = regexp.MustCompile("\x1b]8;[^\x07\x1b]*(?:\x07|\x1b\\\\)")
	eraseLinePattern = regexp.MustCompile("\x1b\\[[0-2]?K")
)

func ansiStrip(text string) string {
	return ansi.Strip(text)
}

// cleanRendered drops what fitLine cannot measure from a filter's row.
func cleanRendered(row string) string {
	row = hyperlinkPattern.ReplaceAllString(row, "")
	row = eraseLinePattern.ReplaceAllString(row, "")
	return strings.ReplaceAll(row, "\t", "    ")
}

// fitLine cuts or pads a line to exactly width cells, so a column next to
// it starts where it should; colours are reset at its end.
func fitLine(line string, width int) string {
	if width <= 0 {
		return ""
	}
	line = cleanRendered(line)
	if ansi.StringWidth(line) > width {
		line = ansi.Truncate(line, width, "…")
	}
	if strings.Contains(line, "\x1b[") {
		line += "\x1b[m"
	}
	return line + strings.Repeat(" ", width-ansi.StringWidth(line))
}

// plainText keeps tool output displayable: no escape sequences, carriage
// returns or tabs.
func plainText(text string) string {
	text = ansi.Strip(text)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.ReplaceAll(text, "\t", "    ")
}

// wrapText wraps each line of text to width cells.
func wrapText(text string, width int) []string {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return nil
	}
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		lines = append(lines, strings.Split(ansi.Wrap(line, max(width, 1), ""), "\n")...)
	}
	return lines
}
