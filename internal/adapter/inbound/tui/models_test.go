package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var testModels = []domain.AgentModel{
	{ID: "default", Resolved: "claude-opus-5-5", Name: "Default (recommended)", Description: "Opus 5.5 · Best for everyday tasks"},
	{ID: "opus", Resolved: "claude-opus-5-5", Name: "Opus 5.5", Description: "For complex work"},
	{ID: "haiku", Resolved: "claude-haiku-5-5", Name: "Haiku 5.5", Description: "Fastest for quick answers"},
}

func TestModelCommandSwitchesTheNamedModel(t *testing.T) {
	chat := &fakeChat{models: testModels}
	chatModel := newTestModel(chat)

	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("model opus 5.5")})...)
	if !slices.Equal(chat.modelsSet, []string{"opus"}) {
		t.Fatalf("set %v", chat.modelsSet)
	}
	if chatModel.notice != "model: Opus 5.5" {
		t.Errorf("notice %q", chatModel.notice)
	}

	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("model gpt")})...)
	if !strings.Contains(chatModel.notice, "not found") {
		t.Errorf("unknown model notice %q", chatModel.notice)
	}

	updated, _ := chatModel.Update(updateMsg{update: domain.ModelChanged{Model: testModels[1]}})
	chatModel = updated.(model)
	if header := ansiStrip(chatModel.headerView()); !strings.Contains(header, "Opus 5.5") {
		t.Errorf("header %q", header)
	}
}

func TestModelsListPicksAModel(t *testing.T) {
	chat := &fakeChat{models: testModels}
	chatModel := newTestModel(chat)
	updated, _ := chatModel.Update(updateMsg{update: domain.SessionBound{SessionID: "s1", Model: "opus-5-5"}})
	chatModel = updated.(model)

	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("models")})...)
	if !chatModel.modelChoice.open {
		t.Fatal(":models did not open")
	}
	body := ansiStrip(chatModel.bodyView())
	for _, want := range []string{"Models · using opus-5-5", "▸ Default (recommended)", "Haiku 5.5", "Fastest for quick answers"} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %q:\n%s", want, body)
		}
	}

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'), enterKey)
	if chatModel.modelChoice.open {
		t.Error("list still open after enter")
	}
	if !slices.Equal(chat.modelsSet, []string{"haiku"}) {
		t.Errorf("set %v", chat.modelsSet)
	}
	if chat.modelsLoads != 1 {
		t.Errorf("loaded the models %d times", chat.modelsLoads)
	}
}

func TestModelCompletesKnownModels(t *testing.T) {
	chat := &fakeChat{models: testModels}
	chatModel := newTestModel(chat)
	chatModel = pressAndRun(t, chatModel, letter(':'))
	for _, character := range "model h" {
		chatModel, _ = press(t, chatModel, letter(character))
	}
	chatModel, _ = press(t, chatModel, tea.KeyPressMsg{Code: tea.KeyTab})
	if chatModel.command.text != "model haiku" {
		t.Errorf("completed to %q", chatModel.command.text)
	}
}
