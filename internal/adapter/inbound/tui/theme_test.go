package tui

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

func TestLoadTheme(t *testing.T) {
	dir := t.TempDir()
	if theme, err := LoadTheme(filepath.Join(dir, "missing.json")); err != nil || theme != (Theme{}) {
		t.Errorf("missing file: %+v, %v", theme, err)
	}
	path := filepath.Join(dir, "theme.json")
	if err := os.WriteFile(path, []byte(`{"bg":"#24273a","accent":"#c6a0f6","unknown":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if theme, err := LoadTheme(path); err != nil || theme.Background != "#24273a" || theme.Accent != "#c6a0f6" {
		t.Errorf("theme %+v, %v", theme, err)
	}
	if err := os.WriteFile(path, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTheme(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("broken file: %v", err)
	}
}

func TestThemeColoursTheStyles(t *testing.T) {
	t.Cleanup(func() { applyTheme(Theme{}) })
	applyTheme(Theme{Muted: "#8087a2", Error: "#ed8796"})
	if rendered := dimStyle.Render("x"); !strings.Contains(rendered, "38;2;128;135;162") {
		t.Errorf("muted %q", rendered)
	}
	if rendered := removedStyle.Render("x"); !strings.Contains(rendered, "38;2;237;135;150") {
		t.Errorf("error %q", rendered)
	}
	if rendered := addedStyle.Render("x"); !strings.Contains(rendered, "\x1b[32m") {
		t.Errorf("unset role lost its ANSI default: %q", rendered)
	}
}

func TestThemeBackgroundWinsOverTheTerminals(t *testing.T) {
	chatModel := newModel(t.Context(), &fakeChat{}, Options{Name: "work", Theme: Theme{Background: "#24273a"}})
	for _, msg := range []tea.Msg{
		tea.WindowSizeMsg{Width: 80, Height: 30},
		tea.ColorProfileMsg{Profile: colorprofile.TrueColor},
		tea.BackgroundColorMsg{Color: color.Black},
	} {
		updated, _ := chatModel.Update(msg)
		chatModel = updated.(model)
	}
	if !strings.HasPrefix(chatModel.View().Content, macchiatoBase) {
		t.Errorf("view starts %q", chatModel.View().Content[:40])
	}
}
