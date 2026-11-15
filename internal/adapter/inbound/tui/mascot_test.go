package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func tallTestModel(chat *fakeChat) model {
	updated, _ := newTestModel(chat).Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return updated.(model)
}

func TestSplashShowsUntilTheAgentSpeaks(t *testing.T) {
	chatModel := tallTestModel(&fakeChat{})
	if view := plainView(chatModel); !strings.Contains(view, "What is my purpose?") || !strings.Contains(view, "▀") {
		t.Fatalf("no splash in a new session:\n%s", view)
	}
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserText{Text: "hello"}})
	if view := plainView(chatModel); !strings.Contains(view, "What is my purpose?") || !strings.Contains(view, "hello") {
		t.Fatalf("splash or message gone before the agent answered:\n%s", view)
	}
	chatModel = apply(chatModel, domain.ReplyStreamed{Text: "Hi"})
	if view := plainView(chatModel); strings.Contains(view, "What is my purpose?") {
		t.Errorf("splash stays after the agent's output:\n%s", view)
	}
}

func TestResumedSessionHasNoSplash(t *testing.T) {
	chatModel := tallTestModel(&fakeChat{history: []domain.ChatEntry{domain.AgentReply{Text: "done"}}})
	if view := plainView(chatModel); strings.Contains(view, "What is my purpose?") {
		t.Errorf("splash in a resumed session:\n%s", view)
	}
}

func TestSplashFitsTheBlock(t *testing.T) {
	if splash(mascotWidth-1, 40) != "" || splash(80, len(mascotLines)) != "" {
		t.Error("splash drawn where it does not fit")
	}
	block := splash(mascotWidth, 30)
	if lines := strings.Count(block, "\n"); lines != 30 {
		t.Errorf("block has %d lines, want 30", lines)
	}
	if strings.Contains(block, "purpose") {
		t.Error("quotes drawn without room for them")
	}
}

func TestHeaderShowsTheIcon(t *testing.T) {
	lines := strings.SplitN(plainView(newTestModel(&fakeChat{})), "\n", 5)
	if strings.TrimSpace(lines[0]) != "" {
		t.Errorf("no margin above the header: %q", lines[0])
	}
	for index, line := range lines[1:4] {
		icon, frame, found := strings.Cut(strings.TrimSpace(line), " ")
		if !found || lipgloss.Width(icon) != headerIconWidth || !strings.ContainsAny(icon, "▀▄") || !strings.ContainsAny(frame, "╭│╰") {
			t.Errorf("header line %d %q", index, line)
		}
	}
}
