package tui

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var ctrlG = tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}

// fakeEditor stands in for $EDITOR: it records what it was given to edit
// and writes its reply into the file.
type fakeEditor struct {
	path   string
	line   int
	opened string
	reply  string
	done   tea.ExecCallback
}

func (editor *fakeEditor) edit(path string, line int, done tea.ExecCallback) tea.Cmd {
	content, _ := os.ReadFile(path)
	editor.path, editor.line, editor.opened, editor.done = path, line, string(content), done
	_ = os.WriteFile(path, []byte(editor.reply), 0o600)
	return func() tea.Msg { return done(nil) }
}

func finishEditing(chatModel model, editor *fakeEditor, exitErr error) model {
	updated, _ := chatModel.Update(editor.done(exitErr))
	return updated.(model)
}

func TestCtrlGEditsThePromptInTheEditor(t *testing.T) {
	for _, test := range []struct {
		name      string
		inserting bool
	}{
		{"from normal mode", false},
		{"from insert mode", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			editor := &fakeEditor{reply: "edited\nprompt\n"}
			chatModel := typeText(t, newTestModel(&fakeChat{}), "draft")
			chatModel.editor = editor.edit
			if test.inserting {
				chatModel, _ = press(t, chatModel, letter('A'))
			}
			chatModel, _ = press(t, chatModel, ctrlG)
			if editor.done == nil || editor.opened != "draft" {
				t.Fatalf("editor opened %q", editor.opened)
			}
			chatModel = finishEditing(chatModel, editor, nil)
			if got := chatModel.input.Value(); got != "edited\nprompt" {
				t.Errorf("input %q", got)
			}
			if chatModel.inserting != test.inserting {
				t.Errorf("mode changed: inserting %v", chatModel.inserting)
			}
			if _, err := os.Stat(editor.path); !os.IsNotExist(err) {
				t.Errorf("temp file left: %v", err)
			}
		})
	}
}

func TestFailedEditorKeepsTheInput(t *testing.T) {
	editor := &fakeEditor{reply: "half-written"}
	chatModel := typeText(t, newTestModel(&fakeChat{}), "draft")
	chatModel.editor = editor.edit
	chatModel, _ = press(t, chatModel, ctrlG)
	chatModel = finishEditing(chatModel, editor, errors.New("exit status 1"))
	if got := chatModel.input.Value(); got != "draft" {
		t.Errorf("input %q", got)
	}
	if !strings.Contains(plainView(chatModel), "exit status 1") {
		t.Errorf("no notice:\n%s", plainView(chatModel))
	}
	if _, err := os.Stat(editor.path); !os.IsNotExist(err) {
		t.Errorf("temp file left: %v", err)
	}
}

func TestCtrlGNeedsTheMainAgentsInput(t *testing.T) {
	editor := &fakeEditor{}
	chatModel := newTestModel(&fakeChat{})
	chatModel.editor = editor.edit
	chatModel.agent = "subagent"
	press(t, chatModel, ctrlG)
	if editor.done != nil {
		t.Error("editor opened in a subagent's view")
	}
}

func TestEditorArgv(t *testing.T) {
	for _, test := range []struct {
		editor string
		line   int
		want   []string
	}{
		{"", 0, []string{"vi", "/tmp/a.md"}},
		{"  ", 0, []string{"vi", "/tmp/a.md"}},
		{"nvim", 0, []string{"nvim", "/tmp/a.md"}},
		{"code --wait", 0, []string{"code", "--wait", "/tmp/a.md"}},
		{"", 7, []string{"vi", "+7", "/tmp/a.md"}},
		{"/usr/bin/nvim -u NONE", 7, []string{"/usr/bin/nvim", "-u", "NONE", "+7", "/tmp/a.md"}},
		{"emacsclient -t", 7, []string{"emacsclient", "-t", "+7", "/tmp/a.md"}},
		{"hx", 7, []string{"hx", "/tmp/a.md:7"}},
		{"code --wait", 7, []string{"code", "--wait", "--goto", "/tmp/a.md:7"}},
		{"ed", 7, []string{"ed", "/tmp/a.md"}},
	} {
		if got := editorArgv(test.editor, "/tmp/a.md", test.line); !slices.Equal(got, test.want) {
			t.Errorf("editorArgv(%q, %d) = %q, want %q", test.editor, test.line, got, test.want)
		}
	}
}

func TestInputGrowsWithItsContent(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	emptyHeight, emptyChat := chatModel.input.Height(), chatModel.viewport.Height()
	if emptyHeight != 1 {
		t.Fatalf("empty input is %d rows", emptyHeight)
	}

	chatModel = typeText(t, chatModel, strings.Repeat("wrapping words ", 12))
	wrappedHeight := chatModel.input.Height()
	if wrappedHeight < 2 {
		t.Fatalf("soft-wrapped input is %d rows", wrappedHeight)
	}
	if grown := wrappedHeight - emptyHeight; chatModel.viewport.Height() != emptyChat-grown {
		t.Errorf("chat is %d rows, want %d", chatModel.viewport.Height(), emptyChat-grown)
	}

	updated, _ := chatModel.Update(tea.PasteMsg{Content: strings.Repeat("\nline", 40)})
	chatModel = updated.(model)
	if got, limit := chatModel.input.Height(), chatModel.inputMaxHeight(); got != limit {
		t.Errorf("long input is %d rows, want the limit %d", got, limit)
	}
	if got := strings.Count(chatModel.input.Value(), "\n"); got != 40 {
		t.Errorf("input lost lines past the limit: %d newlines", got)
	}
	if lines := strings.Count(plainView(chatModel), "\n") + 1; lines != chatModel.height {
		t.Errorf("view is %d lines on a %d line window", lines, chatModel.height)
	}

	chatModel, _ = press(t, chatModel, ctrlC)
	if chatModel.input.Height() != 1 || chatModel.viewport.Height() != emptyChat {
		t.Errorf("cleared input is %d rows, chat %d", chatModel.input.Height(), chatModel.viewport.Height())
	}
}
