package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io/fs"
	"os"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Theme sets the TUI's colours by role, named like the roles of a desktop
// theme, e.g. a Nix-generated one. A role left empty keeps its basic ANSI
// colour, which follows the terminal's palette.
type Theme struct {
	Background  string `json:"bg"`
	Accent      string `json:"accent"`
	AccentAlt   string `json:"accentAlt"`
	Border      string `json:"border"`
	BorderFocus string `json:"borderFocus"`
	HeaderBg    string `json:"headerBg"`
	Muted       string `json:"muted"`
	Info        string `json:"info"`
	Success     string `json:"success"`
	Warning     string `json:"warning"`
	Error       string `json:"error"`
}

// LoadTheme reads a theme file; a missing one is the default theme.
func LoadTheme(path string) (Theme, error) {
	var theme Theme
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return theme, nil
	}
	if err != nil {
		return theme, err
	}
	if err := json.Unmarshal(content, &theme); err != nil {
		return Theme{}, fmt.Errorf("theme %s: %w", path, err)
	}
	return theme, nil
}

// backgroundColor is the theme's background, nil if it sets none.
func (theme Theme) backgroundColor() color.Color {
	if theme.Background == "" {
		return nil
	}
	return lipgloss.Color(theme.Background)
}

func role(value, ansiDefault string) color.Color {
	if value == "" {
		return lipgloss.Color(ansiDefault)
	}
	return lipgloss.Color(value)
}

var (
	dimStyle, toolStyle, errorStyle, warningStyle                  lipgloss.Style
	addedStyle, removedStyle, modifiedStyle, doneStyle, quoteStyle lipgloss.Style
	cardStyle, cardTitleStyle, sentPromptStyle, subagentStyle      lipgloss.Style
	statusStyle, statusBusyStyle, promptStyle, inputBoxStyle       lipgloss.Style
	normalModeStyle, insertModeStyle, commandModeStyle             lipgloss.Style
	ghostStyle, colonStyle, commandBoxStyle, focusedInputBoxStyle  lipgloss.Style
	commentBorderStyle                                             lipgloss.Style
	// cursorBackground is the SGR sequence setting off the diff cursor's row.
	cursorBackground string
)

func init() { applyTheme(Theme{}) }

// applyTheme sets the styles from a theme. Run calls it once before the
// program starts; the styles are read-only from then on.
func applyTheme(theme Theme) {
	accent := role(theme.Accent, "3")
	accentAlt := role(theme.AccentAlt, "5")
	border := role(theme.Border, "8")
	headerBg := role(theme.HeaderBg, "8")
	cursorBackground = ansi.Style{}.BackgroundColor(headerBg).String()
	muted := role(theme.Muted, "8")
	info := role(theme.Info, "6")
	success := role(theme.Success, "2")
	warning := role(theme.Warning, "3")
	failure := role(theme.Error, "1")
	badgeText := role(theme.Background, "0")
	modeBadge := lipgloss.NewStyle().Bold(true).Foreground(badgeText)
	frame := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)

	dimStyle = lipgloss.NewStyle().Foreground(muted)
	toolStyle = lipgloss.NewStyle().Foreground(info)
	errorStyle = lipgloss.NewStyle().Foreground(failure)
	warningStyle = lipgloss.NewStyle().Foreground(warning)
	addedStyle = lipgloss.NewStyle().Foreground(success)
	removedStyle = lipgloss.NewStyle().Foreground(failure)
	modifiedStyle = lipgloss.NewStyle().Foreground(warning)
	doneStyle = lipgloss.NewStyle().Foreground(success)
	quoteStyle = lipgloss.NewStyle().Foreground(success)
	subagentStyle = lipgloss.NewStyle().Foreground(accentAlt)
	cardStyle = frame.BorderForeground(border)
	commentBorderStyle = lipgloss.NewStyle().Foreground(border)
	cardTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(accentAlt)
	sentPromptStyle = lipgloss.NewStyle().
		Background(headerBg).
		Border(lipgloss.ThickBorder(), false, false, false, true).
		BorderForeground(role(theme.Accent, "4")).
		BorderBackground(headerBg).
		Padding(0, 1)
	statusStyle = lipgloss.NewStyle().Foreground(muted)
	statusBusyStyle = lipgloss.NewStyle().Foreground(warning)
	promptStyle = frame.BorderForeground(accent)
	inputBoxStyle = frame.BorderForeground(border)
	focusedInputBoxStyle = frame.BorderForeground(role(theme.BorderFocus, "8"))
	normalModeStyle = modeBadge.Background(role(theme.Accent, "4"))
	insertModeStyle = modeBadge.Background(success)
	commandModeStyle = modeBadge.Background(warning)
	ghostStyle = lipgloss.NewStyle().Foreground(muted)
	colonStyle = lipgloss.NewStyle().Bold(true).Foreground(accent)
	commandBoxStyle = frame.BorderForeground(accent)
}
