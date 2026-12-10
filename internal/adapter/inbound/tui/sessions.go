package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// Exit tells what the user left the chat for.
type Exit struct {
	// Switch is set when the user chose another session to open.
	Switch bool
	// SessionID is that session, "" for a new one.
	SessionID string
}

// newSessionArgument is :session's argument for a new session.
const newSessionArgument = "new"

// sessionChoice is the :sessions list, shown instead of the chat. Row 0
// starts a new session; row n is sessions[n-1]. The first startedHere
// sessions began where the agent runs, the rest elsewhere.
type sessionChoice struct {
	open        bool
	selected    int
	sessions    []domain.SessionSummary
	startedHere int
	loaded      bool
	loading     bool
	loadErr     string
}

type sessionsLoadedMsg struct {
	sessions []domain.SessionSummary
	err      error
}

// sessionFoundMsg answers :session <id>.
type sessionFoundMsg struct {
	session domain.SessionSummary
	err     error
}

func (chatModel model) canSwitchSessions() bool {
	return chatModel.listSessions != nil && chatModel.chat.Capabilities().Resume
}

// loadSessions reads the session logs, off the UI loop.
func (chatModel *model) loadSessions() tea.Cmd {
	choice := &chatModel.sessionChoice
	if !chatModel.canSwitchSessions() || choice.loading {
		return nil
	}
	choice.loading, choice.loadErr = true, ""
	listSessions := chatModel.listSessions
	return func() tea.Msg {
		sessions, err := listSessions()
		return sessionsLoadedMsg{sessions: sessions, err: err}
	}
}

func (chatModel *model) sessionsLoaded(msg sessionsLoadedMsg) {
	choice := &chatModel.sessionChoice
	choice.loading = false
	if msg.err != nil {
		choice.loadErr = msg.err.Error()
		return
	}
	choice.sessions, choice.startedHere = chatModel.groupByOrigin(msg.sessions)
	choice.loaded = true
	if choice.open {
		choice.selected = chatModel.currentSessionRow()
	}
}

// groupByOrigin puts the sessions that began in the agent dir first, each
// group still most recently used first.
func (chatModel model) groupByOrigin(sessions []domain.SessionSummary) ([]domain.SessionSummary, int) {
	workspace := chatModel.chat.Workspace()
	agentDir := agentDirOf(workspace)
	var here, elsewhere []domain.SessionSummary
	for _, summary := range sessions {
		if summary.StartedIn(workspace.Root) == agentDir {
			here = append(here, summary)
		} else {
			elsewhere = append(elsewhere, summary)
		}
	}
	return append(here, elsewhere...), len(here)
}

func agentDirOf(workspace domain.Workspace) string {
	if workspace.AgentDir == "" {
		return workspace.Root
	}
	return workspace.AgentDir
}

// dirName names dir as the header does: the root's name, then the path
// below it, e.g. "project/api".
func dirName(root, dir string) string {
	relative, err := filepath.Rel(root, dir)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return dir
	}
	return filepath.Join(filepath.Base(root), relative)
}

// currentSessionRow is the row of the session in use, 0 for a new one.
func (chatModel model) currentSessionRow() int {
	current := chatModel.chat.SessionID()
	for index, summary := range chatModel.sessionChoice.sessions {
		if current != "" && summary.ID == current {
			return index + 1
		}
	}
	return 0
}

func (chatModel *model) openSessions() tea.Cmd {
	if !chatModel.canSwitchSessions() {
		chatModel.notice = "the agent cannot resume sessions"
		return nil
	}
	chatModel.closeViews()
	chatModel.sessionChoice.open = true
	chatModel.sessionChoice.selected = chatModel.currentSessionRow()
	chatModel.pane.focused = false
	return chatModel.loadSessions()
}

// findSession looks up :session's argument in a fresh list, as the cached
// one may miss a session started since.
func (chatModel *model) findSession(sessionID string) tea.Cmd {
	if !chatModel.canSwitchSessions() {
		chatModel.notice = "the agent cannot resume sessions"
		return nil
	}
	if sessionID == newSessionArgument {
		return chatModel.switchSession(domain.SessionSummary{})
	}
	listSessions := chatModel.listSessions
	return func() tea.Msg {
		sessions, err := listSessions()
		if err != nil {
			return sessionFoundMsg{err: err}
		}
		found, err := domain.FindSession(sessions, sessionID)
		return sessionFoundMsg{session: found, err: err}
	}
}

func (chatModel *model) sessionFound(msg sessionFoundMsg) tea.Cmd {
	if msg.err != nil {
		chatModel.notice = "session: " + msg.err.Error()
		return nil
	}
	return chatModel.switchSession(msg.session)
}

// switchSession leaves the chat for target, the zero summary for a new
// session; it asks first while a turn or background tasks run.
func (chatModel *model) switchSession(target domain.SessionSummary) tea.Cmd {
	current := chatModel.chat.SessionID()
	switch {
	case target.ID == current && current == "":
		chatModel.notice = "this is a new session already"
		return nil
	case target.ID == current:
		chatModel.notice = "this is session " + shortID(current) + " already"
		return nil
	case target.InUse:
		chatModel.notice = "session " + shortID(target.ID) + " is open in another butterbot"
		return nil
	}
	chatModel.sessionChoice.open = false
	chatModel.exit = Exit{Switch: true, SessionID: target.ID}
	return chatModel.quit()
}

func (chatModel *model) handleSessionsKey(keystroke string) tea.Cmd {
	choice := &chatModel.sessionChoice
	last := len(choice.sessions)
	switch keystroke {
	case "j", "down":
		choice.selected = min(choice.selected+1, last)
	case "k", "up":
		choice.selected = max(choice.selected-1, 0)
	case "g", "home":
		choice.selected = 0
	case "G", "end":
		choice.selected = last
	case "enter":
		if !choice.loaded {
			return nil
		}
		if choice.selected == 0 {
			return chatModel.switchSession(domain.SessionSummary{})
		}
		return chatModel.switchSession(choice.sessions[choice.selected-1])
	case "esc", "q":
		choice.open = false
	}
	return nil
}

// sessionsLines draws :sessions as height lines of width cells.
func (chatModel model) sessionsLines(width, height int) []string {
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	lines := chatModel.sessionsContent(inner, height, time.Now())
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) sessionsContent(width, height int, now time.Time) []string {
	choice := chatModel.sessionChoice
	lines := []string{lipgloss.NewStyle().Bold(true).Render("Sessions"), ""}
	switch {
	case choice.loadErr != "":
		return append(lines, errorStyle.Render(choice.loadErr))
	case !choice.loaded:
		return append(lines, dimStyle.Render("loading…"))
	}
	current := chatModel.currentSessionRow()
	firstElsewhere := choice.startedHere + 1
	listHeight := height - len(lines)
	if firstElsewhere <= len(choice.sessions) {
		listHeight--
	}
	listHeight = max(listHeight, 1)
	offset := max(choice.selected-listHeight+1, 0)
	root := chatModel.chat.Workspace().Root
	dirWidth := 0
	for _, summary := range choice.sessions {
		dirWidth = max(dirWidth, lipgloss.Width(dirName(root, summary.StartedIn(root))))
	}
	for index := offset; index < min(len(choice.sessions)+1, offset+listHeight); index++ {
		if index == firstElsewhere {
			lines = append(lines, dimStyle.Render("── started in other directories ──"))
		}
		marker := "  "
		if index == current {
			marker = "▸ "
		}
		row, openElsewhere := "+ new session", false
		if index > 0 {
			summary := choice.sessions[index-1]
			openElsewhere = summary.InUse && index != current
			row = sessionRow(summary, now, dirName(root, summary.StartedIn(root)), dirWidth, openElsewhere)
		}
		line := marker + row
		switch {
		case index == choice.selected:
			line = selectedStyle.Render(fitLine(line, width))
		case openElsewhere:
			line = dimStyle.Render(line)
		}
		lines = append(lines, line)
	}
	return lines
}

// sessionRow shows dir, where the session began, in a column dirWidth wide.
func sessionRow(summary domain.SessionSummary, now time.Time, dir string, dirWidth int, openElsewhere bool) string {
	firstMessage, _, _ := strings.Cut(strings.TrimSpace(summary.FirstMessage), "\n")
	if firstMessage == "" {
		firstMessage = "(no message)"
	}
	row := fmt.Sprintf("%-8s  %-10s  %8s  %-*s  %s", shortID(summary.ID), lastUsedText(now, summary.LastUsed),
		fmt.Sprintf("%d %s", summary.Turns, plural(summary.Turns, "turn", "turns")), dirWidth, dir, firstMessage)
	if openElsewhere {
		row += "  (open elsewhere)"
	}
	return row
}

func lastUsedText(now, lastUsed time.Time) string {
	age := now.Sub(lastUsed)
	switch {
	case age < time.Minute:
		return "just now"
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", int(age/time.Minute))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(age/time.Hour))
	case age < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(age/(24*time.Hour)))
	}
	return lastUsed.Format("2006-01-02")
}

// sessionCompletions are what :session completes to: new, then short IDs.
func (chatModel model) sessionCompletions() []string {
	completions := []string{newSessionArgument}
	for _, summary := range chatModel.sessionChoice.sessions {
		completions = append(completions, shortID(summary.ID))
	}
	return completions
}
