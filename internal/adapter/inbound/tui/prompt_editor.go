package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// fileEditor edits the file at path, at line when it is above 0, the TUI
// suspended meanwhile, and reports how the editor exited through done.
type fileEditor func(path string, line int, done tea.ExecCallback) tea.Cmd

type promptEditedMsg struct {
	path string
	err  error
}

func externalEditor(path string, line int, done tea.ExecCallback) tea.Cmd {
	argv := editorArgv(os.Getenv("EDITOR"), path, line)
	return tea.ExecProcess(exec.Command(argv[0], argv[1:]...), done)
}

// editorArgv splits $EDITOR, which may carry flags such as "code --wait",
// and asks for line in the editor's own syntax; an editor of unknown syntax
// opens the file at its start.
func editorArgv(editor, path string, line int) []string {
	argv := strings.Fields(editor)
	if len(argv) == 0 {
		argv = []string{"vi"}
	}
	if line <= 0 {
		return append(argv, path)
	}
	at := strconv.Itoa(line)
	switch filepath.Base(argv[0]) {
	case "vi", "vim", "nvim", "gvim", "nano", "emacs", "emacsclient", "kak", "micro", "joe", "mg":
		return append(argv, "+"+at, path)
	case "hx", "helix", "subl", "zed", "zeditor":
		return append(argv, path+":"+at)
	case "code", "code-insiders", "codium", "cursor":
		return append(argv, "--goto", path+":"+at)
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
	return chatModel.editor(path, 0, func(err error) tea.Msg {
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
