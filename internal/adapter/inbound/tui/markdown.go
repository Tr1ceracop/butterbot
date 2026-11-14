package tui

import (
	"strings"

	"charm.land/glamour/v2"
	glamouransi "charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// markdownStyle uses only the 16 ANSI colours and the default foreground,
// so replies follow the terminal's theme on light and dark backgrounds.
var markdownStyle = glamouransi.StyleConfig{
	BlockQuote: glamouransi.StyleBlock{
		StylePrimitive: glamouransi.StylePrimitive{Color: new("8")},
		Indent:         new(uint(1)),
		IndentToken:    new("│ "),
	},
	List: glamouransi.StyleList{LevelIndent: 2},
	Heading: glamouransi.StyleBlock{
		StylePrimitive: glamouransi.StylePrimitive{Color: new("5"), Bold: new(true)},
	},
	H1:             glamouransi.StyleBlock{StylePrimitive: glamouransi.StylePrimitive{Underline: new(true)}},
	Strikethrough:  glamouransi.StylePrimitive{CrossedOut: new(true)},
	Emph:           glamouransi.StylePrimitive{Italic: new(true)},
	Strong:         glamouransi.StylePrimitive{Bold: new(true)},
	HorizontalRule: glamouransi.StylePrimitive{Color: new("8"), Format: "────────"},
	Item:           glamouransi.StylePrimitive{BlockPrefix: "• "},
	Enumeration:    glamouransi.StylePrimitive{BlockPrefix: ". "},
	Task:           glamouransi.StyleTask{Ticked: "[✓] ", Unticked: "[ ] "},
	Link:           glamouransi.StylePrimitive{Color: new("4"), Underline: new(true)},
	LinkText:       glamouransi.StylePrimitive{Color: new("4"), Bold: new(true)},
	Image:          glamouransi.StylePrimitive{Color: new("4"), Underline: new(true)},
	ImageText:      glamouransi.StylePrimitive{Color: new("8"), Format: "Image: {{.text}} →"},
	Code: glamouransi.StyleBlock{
		StylePrimitive: glamouransi.StylePrimitive{Color: new("6")},
	},
	CodeBlock: glamouransi.StyleCodeBlock{
		StyleBlock: glamouransi.StyleBlock{Margin: new(uint(2))},
		Chroma:     &chromaANSI,
	},
	Table: glamouransi.StyleTable{
		CenterSeparator: new("┼"),
		ColumnSeparator: new("│"),
		RowSeparator:    new("─"),
	},
	DefinitionDescription: glamouransi.StylePrimitive{BlockPrefix: "\n  "},
}

// Chroma colours are given as the exact entries of chroma's "terminal16"
// table, which turns them into the plain ANSI codes 30–37 and 90–97.
const (
	chromaRed         = "#7f0000"
	chromaGreen       = "#007f00"
	chromaYellow      = "#7f7fe0"
	chromaBlue        = "#00007f"
	chromaMagenta     = "#7f007f"
	chromaCyan        = "#007f7f"
	chromaBrightBlack = "#555555"
)

var chromaANSI = glamouransi.Chroma{
	Error:               glamouransi.StylePrimitive{Color: new(chromaRed)},
	Comment:             glamouransi.StylePrimitive{Color: new(chromaBrightBlack), Italic: new(true)},
	CommentPreproc:      glamouransi.StylePrimitive{Color: new(chromaMagenta)},
	Keyword:             glamouransi.StylePrimitive{Color: new(chromaBlue)},
	KeywordReserved:     glamouransi.StylePrimitive{Color: new(chromaMagenta)},
	KeywordNamespace:    glamouransi.StylePrimitive{Color: new(chromaMagenta)},
	KeywordType:         glamouransi.StylePrimitive{Color: new(chromaCyan)},
	Operator:            glamouransi.StylePrimitive{Color: new(chromaRed)},
	NameBuiltin:         glamouransi.StylePrimitive{Color: new(chromaCyan)},
	NameTag:             glamouransi.StylePrimitive{Color: new(chromaBlue)},
	NameAttribute:       glamouransi.StylePrimitive{Color: new(chromaYellow)},
	NameDecorator:       glamouransi.StylePrimitive{Color: new(chromaYellow)},
	NameFunction:        glamouransi.StylePrimitive{Color: new(chromaGreen)},
	LiteralNumber:       glamouransi.StylePrimitive{Color: new(chromaYellow)},
	LiteralString:       glamouransi.StylePrimitive{Color: new(chromaGreen)},
	LiteralStringEscape: glamouransi.StylePrimitive{Color: new(chromaCyan)},
	GenericDeleted:      glamouransi.StylePrimitive{Color: new(chromaRed)},
	GenericInserted:     glamouransi.StylePrimitive{Color: new(chromaGreen)},
	GenericEmph:         glamouransi.StylePrimitive{Italic: new(true)},
	GenericStrong:       glamouransi.StylePrimitive{Bold: new(true)},
	GenericSubheading:   glamouransi.StylePrimitive{Color: new(chromaBrightBlack)},
}

// renderMarkdown renders text wrapped to width, without the blank lines and
// trailing spaces glamour pads with. It falls back to plain wrapped text.
func renderMarkdown(text string, width int) string {
	width = max(width, 20)
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStyles(markdownStyle),
		glamour.WithWordWrap(width),
		glamour.WithChromaFormatter("terminal16"),
	)
	if err != nil {
		return lipgloss.NewStyle().Width(width).Render(text)
	}
	rendered, err := renderer.Render(text)
	if err != nil {
		return lipgloss.NewStyle().Width(width).Render(text)
	}
	var lines []string
	previousBlank := true
	for _, line := range strings.Split(rendered, "\n") {
		// Tabs come through from code blocks; the viewport counts them as one cell.
		line = trimTrailingSpace(strings.ReplaceAll(line, "\t", "    "))
		blank := ansi.Strip(line) == ""
		// glamour leaves double blank lines after nested lists.
		if blank && previousBlank {
			continue
		}
		previousBlank = blank
		if ansi.StringWidth(line) > width {
			line = ansi.Hardwrap(line, width, true)
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 && ansi.Strip(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// trimTrailingSpace drops spaces at the end of a line, also when escape
// sequences sit between them, keeping every escape sequence.
func trimTrailingSpace(line string) string {
	var kept strings.Builder
	var pending []string
	parserState := ansi.NormalState
	for len(line) > 0 {
		sequence, cellWidth, consumed, newState := ansi.DecodeSequence(line, parserState, nil)
		parserState = newState
		line = line[consumed:]
		if cellWidth == 0 || sequence == " " {
			pending = append(pending, sequence)
			continue
		}
		for _, held := range pending {
			kept.WriteString(held)
		}
		pending = pending[:0]
		kept.WriteString(sequence)
	}
	for _, held := range pending {
		if held != " " {
			kept.WriteString(held)
		}
	}
	return kept.String()
}
