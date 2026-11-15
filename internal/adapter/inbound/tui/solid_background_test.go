package tui

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const macchiatoBase = "\x1b[48;2;36;39;58m"

func TestPaintBackgroundSurvivesResets(t *testing.T) {
	painted := paintBackground("a\x1b[1mb\x1b[mc\x1b[49md\x1b[38;5;0me", color.RGBA{R: 36, G: 39, B: 58, A: 255}, 8, 2)
	lines := strings.Split(painted, "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2", len(lines))
	}
	want := macchiatoBase + "a\x1b[1mb\x1b[m" + macchiatoBase + "c\x1b[49m" + macchiatoBase + "d\x1b[38;5;0me   \x1b[m"
	if lines[0] != want {
		t.Errorf("line %q, want %q", lines[0], want)
	}
	if ansi.StringWidth(lines[1]) != 8 || !strings.HasPrefix(lines[1], macchiatoBase) {
		t.Errorf("filler line %q", lines[1])
	}
}

func TestResetsBackground(t *testing.T) {
	for parameters, want := range map[string]bool{
		"": true, "0": true, "49": true, "1;0": true, "0;48;5;3": false,
		"48;2;0;0;0": false, "38;2;0;0;0": false, "38;5;0": false, "1": false, "48:2::1:2:3": false,
	} {
		if got := resetsBackground(parameters); got != want {
			t.Errorf("resetsBackground(%q) = %v, want %v", parameters, got, want)
		}
	}
}

func TestViewIsPaintedOnATrueColourTerminal(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	if strings.Contains(chatModel.View().Content, macchiatoBase) {
		t.Fatal("painted before the terminal answered")
	}
	updated, _ := chatModel.Update(tea.BackgroundColorMsg{Color: color.RGBA{R: 36, G: 39, B: 58, A: 255}})
	chatModel = updated.(model)
	updated, _ = chatModel.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
	if strings.Contains(updated.(model).View().Content, macchiatoBase) {
		t.Fatal("painted on a 256 colour terminal")
	}
	updated, _ = updated.(model).Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	lines := strings.Split(updated.(model).View().Content, "\n")
	if len(lines) != 30 {
		t.Fatalf("%d lines, want 30", len(lines))
	}
	for index, line := range lines {
		if !strings.HasPrefix(line, macchiatoBase) || ansi.StringWidth(line) != 80 {
			t.Errorf("line %d not painted across: %q", index, line)
		}
	}
}
