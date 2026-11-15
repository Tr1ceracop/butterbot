package tui

import (
	"fmt"
	"image/color"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var sgrParameters = regexp.MustCompile(`\x1b\[([0-9;:]*)m`)

// paintBackground gives every cell of the view the terminal's own background
// explicitly: terminals with a translucent window, e.g. alacritty's opacity,
// show the desktop through cells left on the default background.
func paintBackground(content string, background color.Color, width, height int) string {
	red, green, blue, _ := background.RGBA()
	setBackground := fmt.Sprintf("\x1b[48;2;%d;%d;%dm", red>>8, green>>8, blue>>8)
	lines := strings.Split(content, "\n")
	for len(lines) < height {
		lines = append(lines, "")
	}
	for index, line := range lines {
		line = sgrParameters.ReplaceAllStringFunc(line, func(sequence string) string {
			if resetsBackground(sgrParameters.FindStringSubmatch(sequence)[1]) {
				return sequence + setBackground
			}
			return sequence
		})
		if missing := width - ansi.StringWidth(line); missing > 0 {
			line += strings.Repeat(" ", missing)
		}
		lines[index] = setBackground + line + "\x1b[m"
	}
	return strings.Join(lines, "\n")
}

// resetsBackground tells whether an SGR sequence's parameters end in the
// default background: a full reset or 49. Colour arguments of 38/48/58 are
// skipped so a colour value of 0 isn't read as a reset.
func resetsBackground(parameters string) bool {
	if parameters == "" {
		return true
	}
	fields := strings.Split(parameters, ";")
	resets := false
	for index := 0; index < len(fields); index++ {
		switch fields[index] {
		case "", "0", "49":
			resets = true
		case "48":
			resets = false
			fallthrough
		case "38", "58":
			if index+1 < len(fields) {
				switch fields[index+1] {
				case "5":
					index += 2
				case "2":
					index += 4
				}
			}
		default:
			if strings.HasPrefix(fields[index], "48:") {
				resets = false
			}
		}
	}
	return resets
}
