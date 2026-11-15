package tui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// Each character is one pixel; '.' is transparent. Two sprite rows render as
// one terminal line using half blocks, so the row count must stay even.
var mascotSprite = []string{
	"...........WWW.RRRR.................",
	"..........W..WR....R................",
	"..........W..R.....R................",
	"..........W..W.....R.X..............",
	"..........W..W.....R.X..............",
	".......UUUUUUUUUUUUUUUUU............",
	"......HHHHHHHHHHHHHHHHSSS...........",
	"......HHHHHHKKKKHHHHHHSSS...........",
	"......HHHHKKEEEEKKHHHHSSS...........",
	".....GHHHKEEEEEEEEKHHHSSSG..........",
	".....GHHHKEEKKKKEEKHHHSSSG..........",
	"......HHKEEKMLLMKEEKHHSSS...........",
	"......HHKEEKMLMMKEEKHHSSS...........",
	".....DHHKEEKMMMMKEEKHHSSSD..........",
	"....GDHHKEEKMMMMKEEKHHSSSDGD........",
	"....GDHHHKEEKKKKEEKHHHSSS.GD........",
	"....GDHHHKEEEEEEEEKHHHSSS.GD........",
	"....GDHHHHKKEEEEKKHHHHSSS.GD........",
	"....GDHHHHHHKKKKHHHHHHSSS.GD........",
	"....GDHHHHHHHHHHHHHHHHSSS.GD........",
	"....GDSSSSSSSSSSSSSSSSSSS.GD........",
	"....GD...DDDDDDDDDDD..SSS.GD........",
	"...NNN...GGGGGGGGGGD......NNN.......",
	"...NNN....GGGGGGGGD.......NNN.......",
	"....GD....GGGGGGGGD.......GD........",
	"....GD.....GGGGGGD........GD........",
	"....GD......GGGD..........GD........",
	"....GD......GGGD..........GD........",
	"....GD......GGGD..........GD........",
	"....GD......GGGD..........GD........",
	"....GD......GGGD..........GD........",
	"....GD......GGGD..........GD........",
	"...LGGL.....GGGD.........LGGL.......",
	"..L....L..HHHHHHHHHH....L....L......",
	"..L.......BBBBBBBBSS.........L......",
	"...L......BBBBBBBBSS........L.......",
	"..........BBBBBBBBSS................",
	"....TTTTTTTTTTTTTTTTTTT.............",
	"...TTTTTTTTTTTTTTTTTTTTT............",
	"..TTNNTTNNTTNNTTNNTTNNTTT...........",
	"..TTNNTTNNTTNNTTNNTTNNTTT...........",
	"..TTTTTTTTTTTTTTTTTTTTTTT.....YYYYY.",
	"..TTNNTTNNTTNNTTNNTTNNTTT....YYYYYO.",
	"..TTNNTTNNTTNNTTNNTTNNTTT...YYYYYOO.",
	"...TTTTTTTTTTTTTTTTTTTTT....YYYYYO..",
	"....TTTTTTTTTTTTTTTTTTT....PPPPPPPP.",
	"............................PPPPPP..",
	"....................................",
}

var mascotPalette = map[byte]string{
	'W': "#e6c83c", // wires
	'R': "#dc5a28",
	'X': "#c8281e",
	'U': "#c8dae8", // head top
	'H': "#aac3d7", // head front
	'S': "#7891aa", // head side, shadow
	'K': "#1e2328", // outline
	'E': "#647d96", // eye ring
	'M': "#506478", // lens
	'I': "#3c5a78", // the icon's lens, bluer to stand out at its size
	'L': "#e1eef8", // lens glint, claws
	'G': "#7d8c9b", // body
	'D': "#46525f", // body shadow
	'N': "#5f5f66", // joints, wheels
	'B': "#aac3d7", // base
	'T': "#303036", // treads
	'Y': "#f0dc5a", // butter
	'O': "#c8aa32",
	'P': "#e1e1e1", // plate
}

// headerIconSprite fills the header's three lines.
var headerIconSprite = []string{
	"HHHHHHHS",
	"HHKKKHHS",
	"HKILIKHS",
	"HKIIIKHS",
	"HHKKKHHS",
	"HHHHHHHS",
}

const transparentPixel = '.'

var mascotQuotes = []string{`"What is my purpose?"`, "", `"You code."`, "", `"Oh my god..."`}

const (
	// mascotQuoteLine is the sprite line the quotes start beside.
	mascotQuoteLine = 3
	mascotQuoteGap  = 4
)

var (
	mascotLines      = renderSprite(mascotSprite, mascotPalette)
	mascotWidth      = len(mascotSprite[0])
	mascotQuoteWidth = maxWidth(mascotQuotes)

	headerIcon      = strings.Join(renderSprite(headerIconSprite, mascotPalette), "\n")
	headerIconWidth = len(headerIconSprite[0])
)

func renderSprite(sprite []string, palette map[byte]string) []string {
	lines := make([]string, 0, len(sprite)/2)
	for rowIndex := 0; rowIndex+1 < len(sprite); rowIndex += 2 {
		var line strings.Builder
		topRow, bottomRow := sprite[rowIndex], sprite[rowIndex+1]
		for column := range len(topRow) {
			top, bottom := topRow[column], bottomRow[column]
			switch {
			case top == transparentPixel && bottom == transparentPixel:
				line.WriteByte(' ')
			case bottom == transparentPixel:
				line.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(palette[top])).Render("▀"))
			case top == transparentPixel:
				line.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(palette[bottom])).Render("▄"))
			default:
				line.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(palette[top])).Background(lipgloss.Color(palette[bottom])).Render("▀"))
			}
		}
		lines = append(lines, line.String())
	}
	return lines
}

func maxWidth(texts []string) int {
	widest := 0
	for _, text := range texts {
		widest = max(widest, lipgloss.Width(text))
	}
	return widest
}

// splash is the mascot, with its quotes where they fit, centred in a block
// of exactly height lines, each ending in a newline; "" if it doesn't fit.
func splash(width, height int) string {
	// One blank line keeps the mascot off the chat below it.
	if height < len(mascotLines)+1 || width < mascotWidth {
		return ""
	}
	withQuotes := width >= mascotWidth+mascotQuoteGap+mascotQuoteWidth
	blockWidth := mascotWidth
	if withQuotes {
		blockWidth += mascotQuoteGap + mascotQuoteWidth
	}
	indent := strings.Repeat(" ", (width-blockWidth)/2)
	top := (height - len(mascotLines)) / 2
	var block strings.Builder
	block.WriteString(strings.Repeat("\n", top))
	for lineIndex, line := range mascotLines {
		block.WriteString(indent + line)
		if quoteIndex := lineIndex - mascotQuoteLine; withQuotes && quoteIndex >= 0 && quoteIndex < len(mascotQuotes) && mascotQuotes[quoteIndex] != "" {
			block.WriteString(strings.Repeat(" ", mascotQuoteGap) + quoteStyle.Render(mascotQuotes[quoteIndex]))
		}
		block.WriteByte('\n')
	}
	block.WriteString(strings.Repeat("\n", height-top-len(mascotLines)))
	return block.String()
}

// isAgentOutput tells whether an entry is something the agent produced,
// which ends the splash.
func isAgentOutput(entry domain.ChatEntry) bool {
	switch entry.(type) {
	case domain.AgentReply, domain.ToolCalled, domain.TurnRecorded:
		return true
	}
	return false
}

func (chatModel model) showsSplash() bool {
	return !chatModel.agentSpoke && chatModel.agent == "" && chatModel.streaming == "" && !chatModel.thinking
}
