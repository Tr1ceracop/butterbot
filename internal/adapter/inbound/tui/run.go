// Package tui is the terminal front end of a chat with a coding agent.
package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type Options struct {
	// Name and Branch head the screen; an empty Branch is left out.
	Name   string
	Branch string
	// RootDir is cut from the paths tools report.
	RootDir string
	// Notices open the transcript, e.g. warnings from opening the workspace.
	Notices []string
	Theme   Theme
	Input   io.Reader
	Output  io.Writer
	// ListSessions lists the sessions :sessions offers; nil offers none.
	ListSessions func() ([]domain.SessionSummary, error)
	// OpenSessions starts with :sessions open.
	OpenSessions bool
	// Review is what :review shows; nil offers no review.
	Review port.Review
	// OpenReview starts with :review open, on ReviewRepo when it is set.
	OpenReview bool
	ReviewRepo string
	// Forges is what :forges edits; nil offers no forges.
	Forges port.ForgeSettings
	// OpenForges starts with :forges open.
	OpenForges bool
}

// Run shows the chat until the user quits or switches sessions, then
// closes it.
func Run(ctx context.Context, chat port.ChatSession, options Options) (Exit, error) {
	applyTheme(options.Theme)
	programOptions := []tea.ProgramOption{
		tea.WithContext(ctx),
		tea.WithInput(options.Input),
		tea.WithOutput(options.Output),
	}
	if announcesTrueColor(os.Getenv("COLORTERM")) {
		programOptions = append(programOptions, tea.WithColorProfile(colorprofile.TrueColor))
	}
	program := tea.NewProgram(newModel(ctx, chat, options), programOptions...)
	go func() {
		for update := range chat.Updates() {
			program.Send(updateMsg{update: update})
		}
		program.Send(chatClosedMsg{})
	}()
	finalModel, runErr := program.Run()
	if errors.Is(runErr, tea.ErrProgramKilled) && ctx.Err() != nil {
		runErr = nil
	}
	closeChat := chat.Close
	var exit Exit
	if quitModel, ok := finalModel.(model); ok {
		exit = quitModel.exit
		if quitModel.killOnQuit {
			closeChat = chat.Kill
		}
	}
	// The user quit: an agent exiting non-zero on the closed input, e.g.
	// after an interrupted turn, is no error; a crash showed in the chat.
	return exit, errors.Join(runErr, withoutExitErrors(closeChat()))
}

// announcesTrueColor tells whether $COLORTERM promises 24-bit colour. The
// detection ignores it under tmux unless tmux itself claims RGB, and then
// rounds colours to the 256 palette far worse than tmux does when it has to.
func announcesTrueColor(colorTerm string) bool {
	switch strings.ToLower(colorTerm) {
	case "truecolor", "24bit":
		return true
	}
	return false
}

// withoutExitErrors drops agent exits from a possibly joined error and keeps
// the rest, e.g. a failed lock release.
func withoutExitErrors(err error) error {
	if err == nil {
		return nil
	}
	if joined, isJoined := err.(interface{ Unwrap() []error }); isJoined {
		var kept []error
		for _, part := range joined.Unwrap() {
			kept = append(kept, withoutExitErrors(part))
		}
		return errors.Join(kept...)
	}
	if _, exited := errors.AsType[*port.ExitError](err); exited {
		return nil
	}
	return err
}
