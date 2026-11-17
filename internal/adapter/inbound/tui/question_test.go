package tui

import (
	"reflect"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var questionRequest = claudeRequest("q1", "AskUserQuestion", map[string]any{"questions": []any{
	map[string]any{"question": "Which color?", "header": "Color", "multiSelect": false, "options": []any{
		map[string]any{"label": "Red", "description": "Warm"},
		map[string]any{"label": "Blue", "description": "Cold"},
	}},
	map[string]any{"question": "Which fruits?", "header": "Fruits", "multiSelect": true, "options": []any{
		map[string]any{"label": "Apple"},
		map[string]any{"label": "Pear"},
		map[string]any{"label": "Plum"},
	}},
}})

func TestQuestionDialogAnswersEveryQuestion(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := askPermission(newTestModel(chat), questionRequest)
	view := plainView(chatModel)
	assertContains(t, view, "Color · 1 of 2", "Which color?", "1. Red", "Warm", "2. Blue", "3. Other…", "esc decline")
	if strings.Contains(view, "map[") || strings.Contains(view, "y allow") {
		t.Errorf("view:\n%s", view)
	}
	assertFits(t, chatModel, 80)

	chatModel, _ = press(t, chatModel, letter('j'), enterKey)
	assertContains(t, plainView(chatModel), "Fruits · 2 of 2", "[ ] 1. Apple")
	chatModel, _ = press(t, chatModel, letter('1'), letter('j'), letter('j'), letter(' '))
	assertContains(t, plainView(chatModel), "[x] 1. Apple", "[ ] 2. Pear", "[x] 3. Plum")
	if len(chat.answers) != 0 {
		t.Fatal("answered before the last question was done")
	}

	chatModel, _ = press(t, chatModel, enterKey)
	want := domain.PermissionDecision{Allow: true, Answers: [][]string{{"Blue"}, {"Apple", "Plum"}}}
	if got := chat.answers["q1"]; !reflect.DeepEqual(got, want) {
		t.Errorf("decision %+v", got)
	}
	if strings.Contains(plainView(chatModel), "Which color?") {
		t.Error("dialog still shown")
	}
}

func TestQuestionTakesOwnText(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := askPermission(newTestModel(chat), questionRequest)
	chatModel, _ = press(t, chatModel, letter('1'), letter('h'), letter('3'), letter('G'), letter('r'), letter('e'), letter('y'), enterKey)
	assertContains(t, plainView(chatModel), "Fruits · 2 of 2")
	chatModel, _ = press(t, chatModel, letter('h'))
	assertContains(t, plainView(chatModel), "(•) 3. Grey", "( ) 1. Red")

	chatModel, _ = press(t, chatModel, letter('l'), letter('2'), enterKey)
	want := [][]string{{"Grey"}, {"Pear"}}
	if got := chat.answers["q1"]; !got.Allow || !reflect.DeepEqual(got.Answers, want) {
		t.Errorf("decision %+v", got)
	}
}

func TestMultiSelectMayStayEmpty(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := askPermission(newTestModel(chat), questionRequest)
	_, _ = press(t, chatModel, letter('1'), enterKey)
	want := domain.PermissionDecision{Allow: true, Answers: [][]string{{"Red"}, nil}}
	if got := chat.answers["q1"]; !reflect.DeepEqual(got, want) {
		t.Errorf("decision %+v", got)
	}

	chat = &fakeChat{}
	chatModel, _ = askPermission(newTestModel(chat), questionRequest)
	_, _ = press(t, chatModel, letter('1'), letter('l'))
	if got := chat.answers["q1"]; !reflect.DeepEqual(got, want) {
		t.Errorf("l on an empty multi-select: decision %+v", got)
	}
}

func TestQuestionCanBeDeclined(t *testing.T) {
	chat := &fakeChat{}
	chatModel, _ := askPermission(newTestModel(chat), questionRequest)
	chatModel, _ = askPermission(chatModel, editRequest)
	assertContains(t, plainView(chatModel), "1 more waiting")

	chatModel, _ = press(t, chatModel, escKey)
	if got := chat.answers["q1"]; got.Allow || got.Reason == "" {
		t.Errorf("decision %+v", got)
	}
	assertContains(t, plainView(chatModel), "Allow Edit?", "y allow")
}
