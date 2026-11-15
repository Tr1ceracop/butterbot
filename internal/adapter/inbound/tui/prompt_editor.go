package tui

import (
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// promptEditor edits the file at path, the TUI suspended meanwhile, and
// reports how the editor exited through done.
type promptEditor func(path string, done tea.ExecCallback) tea.Cmd

type promptEditedMsg struct {
	path string
	err  error
}

func externalEditor(path string, done tea.ExecCallback) tea.Cmd {
	argv := editorArgv(os.Getenv("EDITOR"), path)
	return tea.ExecProcess(exec.Command(argv[0], argv[1:]...), done)
}

// editorArgv splits $EDITOR, which may carry flags such as "code --wait".
func editorArgv(editor, path string) []string {
	argv := strings.Fields(editor)
	if len(argv) == 0 {
		argv = []string{"vi"}
	}
	return append(argv, path)
}

// editPrompt opens the input in the editor; the edited text replaces it
// once the editor exits cleanly.
func (chatModel *model) editPrompt() tea.Cmd {
	file, err := os.CreateTemp("", "butterbot-prompt-*.md")
	if err != nil {
		chatModel.notice = "editor: " + err.Error()
		return nil
	}
	path := file.Name()
	_, writeErr := file.WriteString(chatModel.input.Value())
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		os.Remove(path)
		chatModel.notice = "editor: " + writeErr.Error()
		return nil
	}
	return chatModel.promptEditor(path, func(err error) tea.Msg {
		return promptEditedMsg{path: path, err: err}
	})
}

func (chatModel *model) promptEdited(msg promptEditedMsg) {
	defer os.Remove(msg.path)
	if msg.err != nil {
		chatModel.notice = "editor: " + msg.err.Error() + "; input kept"
		return
	}
	edited, err := os.ReadFile(msg.path)
	if err != nil {
		chatModel.notice = "editor: " + err.Error()
		return
	}
	chatModel.input.SetValue(strings.TrimRight(string(edited), "\n"))
}
