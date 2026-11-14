package tui

import (
	"errors"
	"os"
	"os/exec"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type hostViewMsg struct {
	command domain.HostCommand
	err     error
}

type hostViewDoneMsg struct {
	err error
}

// openHostView asks for the selected file's full host view; the TUI is
// suspended once the command is known.
func (chatModel *model) openHostView(sideBySide bool) tea.Cmd {
	diff, fileIndex, known := chatModel.selectedFile()
	if !known {
		return nil
	}
	file := diff.Files[fileIndex]
	scope := port.DiffScope{Turn: chatModel.shownTurn()}
	target := port.DiffTarget{Repo: file.Repo, Path: file.Path()}
	ctx, chat := chatModel.ctx, chatModel.chat
	return func() tea.Msg {
		command, err := chat.HostDiffView(ctx, scope, target, sideBySide)
		return hostViewMsg{command: command, err: err}
	}
}

func (chatModel *model) runHostView(msg hostViewMsg) tea.Cmd {
	switch {
	case errors.Is(msg.err, domain.ErrNoSideBySide):
		chatModel.notice = "no side-by-side view: the diff pager is not delta"
		return nil
	case msg.err != nil:
		chatModel.notice = "host view: " + msg.err.Error()
		return nil
	case len(msg.command.Argv) == 0:
		chatModel.notice = "host view: no command"
		return nil
	}
	command := exec.CommandContext(chatModel.ctx, msg.command.Argv[0], msg.command.Argv[1:]...)
	command.Dir = msg.command.Dir
	command.Env = append(os.Environ(), msg.command.Env...)
	return tea.ExecProcess(command, func(err error) tea.Msg { return hostViewDoneMsg{err: err} })
}
