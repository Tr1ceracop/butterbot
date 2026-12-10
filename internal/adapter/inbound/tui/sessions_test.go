package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var testSessions = []domain.SessionSummary{
	{ID: "aaaa1111-0001", LastUsed: time.Now(), FirstMessage: "fix the bug\nin the parser", Turns: 3, InUse: true},
	{ID: "bbbb2222-0002", LastUsed: time.Now().Add(-2 * time.Hour), FirstMessage: "add tests", Turns: 1},
	{ID: "cccc3333-0003", LastUsed: time.Now().Add(-3 * time.Hour), Turns: 0, InUse: true},
}

func sessionsModel(t *testing.T, chat *fakeChat) model {
	t.Helper()
	chatModel := newTestModel(chat)
	chatModel.listSessions = func() ([]domain.SessionSummary, error) { return testSessions, nil }
	return chatModel
}

func expectQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command, want quit")
	}
	if _, quits := cmd().(tea.QuitMsg); !quits {
		t.Fatal("command does not quit")
	}
}

// runFound runs :session <id>'s lookup and returns what its answer does.
func runFound(t *testing.T, chatModel model, cmd tea.Cmd) (model, tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("no lookup")
	}
	found, isFound := cmd().(sessionFoundMsg)
	if !isFound {
		t.Fatal("lookup answered no sessionFoundMsg")
	}
	updated, next := chatModel.Update(found)
	return updated.(model), next
}

func TestSessionsListSwitchesToTheChosenSession(t *testing.T) {
	chatModel := sessionsModel(t, &fakeChat{sessionID: testSessions[0].ID})
	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("sessions")})...)
	if !chatModel.sessionChoice.open {
		t.Fatal(":sessions did not open")
	}
	body := ansiStrip(chatModel.bodyView())
	for _, want := range []string{"Sessions", "+ new session", "▸ aaaa1111", "3 turns", "fix the bug", "2h ago", "(no message)", "(open elsewhere)"} {
		assertContains(t, body, want)
	}
	if strings.Contains(body, "in the parser") {
		t.Errorf("row shows more than the first line:\n%s", body)
	}
	if chatModel.sessionChoice.selected != 1 {
		t.Errorf("selected row %d, want the current session", chatModel.sessionChoice.selected)
	}

	chatModel, cmd := press(t, chatModel, letter('j'), letter('j'), enterKey)
	if cmd != nil || chatModel.exit.Switch {
		t.Error("switched to a session open elsewhere")
	}
	assertContains(t, chatModel.notice, "cccc3333 is open in another butterbot")

	chatModel, cmd = press(t, chatModel, letter('k'), enterKey)
	expectQuit(t, cmd)
	if want := (Exit{Switch: true, SessionID: "bbbb2222-0002"}); chatModel.exit != want {
		t.Errorf("exit %+v, want %+v", chatModel.exit, want)
	}
}

func TestSessionsListPutsSessionsFromOtherDirsLast(t *testing.T) {
	chatModel := newTestModel(&fakeChat{agentDir: "/work/api"})
	now := time.Now()
	chatModel.listSessions = func() ([]domain.SessionSummary, error) {
		return []domain.SessionSummary{
			{ID: "root0000-0001", LastUsed: now, FirstMessage: "in the root"},
			{ID: "apiA0000-0002", LastUsed: now.Add(-time.Hour), FirstMessage: "first in api", AgentDir: "/work/api"},
			{ID: "webB0000-0003", LastUsed: now.Add(-2 * time.Hour), FirstMessage: "in web", AgentDir: "/work/web"},
			{ID: "apiC0000-0004", LastUsed: now.Add(-3 * time.Hour), FirstMessage: "second in api", AgentDir: "/work/api"},
		}, nil
	}
	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("sessions")})...)
	var order []string
	for _, summary := range chatModel.sessionChoice.sessions {
		order = append(order, summary.ID)
	}
	if want := []string{"apiA0000-0002", "apiC0000-0004", "root0000-0001", "webB0000-0003"}; !slices.Equal(order, want) {
		t.Errorf("order %v, want %v", order, want)
	}

	lines := strings.Split(ansiStrip(chatModel.bodyView()), "\n")
	row := func(text string) int {
		t.Helper()
		for index, line := range lines {
			if strings.Contains(line, text) {
				return index
			}
		}
		t.Fatalf("no line with %q in\n%s", text, strings.Join(lines, "\n"))
		return -1
	}
	separator := row("started in other directories")
	if !(row("second in api") < separator && separator < row("in the root")) {
		t.Errorf("separator not between the groups:\n%s", strings.Join(lines, "\n"))
	}
	for message, dir := range map[string]string{"first in api": "work/api", "in the root": "work", "in web": "work/web"} {
		assertContains(t, lines[row(message)], fmt.Sprintf("turns  %-8s  %s", dir, message))
	}

	chatModel, cmd := press(t, chatModel, letter('j'), letter('j'), letter('j'), enterKey)
	expectQuit(t, cmd)
	if chatModel.exit.SessionID != "root0000-0001" {
		t.Errorf("chose %q, want the first session from another dir", chatModel.exit.SessionID)
	}
}

func TestSessionsListStartsANewSession(t *testing.T) {
	chatModel := pressAndRun(t, sessionsModel(t, &fakeChat{sessionID: testSessions[0].ID}), expandCommands([]tea.KeyPressMsg{command("session")})...)
	chatModel, cmd := press(t, chatModel, letter('g'), enterKey)
	expectQuit(t, cmd)
	if want := (Exit{Switch: true}); chatModel.exit != want {
		t.Errorf("exit %+v, want %+v", chatModel.exit, want)
	}
}

func TestSessionCommandSwitchesByIDPrefix(t *testing.T) {
	chatModel := sessionsModel(t, &fakeChat{sessionID: testSessions[0].ID})
	chatModel, cmd := press(t, chatModel, command("session zzz"))
	chatModel, cmd = runFound(t, chatModel, cmd)
	if cmd != nil || chatModel.exit.Switch {
		t.Error("switched to an unknown session")
	}
	assertContains(t, chatModel.notice, "no such session")

	chatModel, cmd = press(t, chatModel, command("session aaaa"))
	chatModel, cmd = runFound(t, chatModel, cmd)
	if cmd != nil || chatModel.exit.Switch {
		t.Error("switched to the current session")
	}
	assertContains(t, chatModel.notice, "this is session aaaa1111 already")

	chatModel, cmd = press(t, chatModel, command("session bbbb"))
	chatModel, cmd = runFound(t, chatModel, cmd)
	expectQuit(t, cmd)
	if want := (Exit{Switch: true, SessionID: "bbbb2222-0002"}); chatModel.exit != want {
		t.Errorf("exit %+v, want %+v", chatModel.exit, want)
	}
}

func TestSessionNewFromANewSessionStays(t *testing.T) {
	chatModel, cmd := press(t, sessionsModel(t, &fakeChat{}), command("session new"))
	if cmd != nil || chatModel.exit.Switch {
		t.Error("left a new session for a new session")
	}
	assertContains(t, chatModel.notice, "new session already")
}

func TestSwitchingDuringATurnAsksFirst(t *testing.T) {
	chatModel := sessionsModel(t, &fakeChat{sessionID: testSessions[0].ID})
	chatModel = apply(chatModel, domain.TurnStarted{Index: 1})
	yesKey := tea.KeyPressMsg{Code: 'y', Text: "y"}
	noKey := tea.KeyPressMsg{Code: 'n', Text: "n"}

	chatModel, cmd := press(t, chatModel, command("session new"))
	if cmd != nil {
		t.Fatal("switched without asking")
	}
	assertContains(t, plainView(chatModel), "A turn is running. Switch sessions and stop the agent? y/n")
	chatModel, _ = press(t, chatModel, noKey)
	if chatModel.exit.Switch || chatModel.confirmingQuit {
		t.Error("n did not keep the session")
	}

	chatModel, _ = press(t, chatModel, command("session new"))
	chatModel, cmd = press(t, chatModel, yesKey)
	expectQuit(t, cmd)
	if !chatModel.exit.Switch || !chatModel.killOnQuit {
		t.Errorf("exit %+v, kill %v", chatModel.exit, chatModel.killOnQuit)
	}
}

func TestOpenSessionsShowsTheListAtStart(t *testing.T) {
	listSessions := func() ([]domain.SessionSummary, error) { return testSessions, nil }
	chatModel := newModel(context.Background(), &fakeChat{}, Options{ListSessions: listSessions, OpenSessions: true})
	chatModel = runCmd(t, chatModel, chatModel.Init())
	if !chatModel.sessionChoice.open || !chatModel.sessionChoice.loaded {
		t.Fatalf("open %v, loaded %v", chatModel.sessionChoice.open, chatModel.sessionChoice.loaded)
	}
	if chatModel.sessionChoice.selected != 0 {
		t.Errorf("selected %d, want the new session's row", chatModel.sessionChoice.selected)
	}
}

func TestSessionsNeedAList(t *testing.T) {
	chatModel, _ := press(t, newTestModel(&fakeChat{}), command("sessions"))
	if chatModel.sessionChoice.open {
		t.Error("opened without a session list")
	}
	assertContains(t, chatModel.notice, "cannot resume sessions")
}

func TestSessionCompletesShortIDs(t *testing.T) {
	chatModel := pressAndRun(t, sessionsModel(t, &fakeChat{}), letter(':'))
	for _, character := range "session b" {
		chatModel, _ = press(t, chatModel, letter(character))
	}
	chatModel, _ = press(t, chatModel, tea.KeyPressMsg{Code: tea.KeyTab})
	if chatModel.command.text != "session bbbb2222" {
		t.Errorf("completed to %q", chatModel.command.text)
	}
}

func TestLastUsedText(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for age, want := range map[time.Duration]string{
		10 * time.Second:    "just now",
		5 * time.Minute:     "5m ago",
		3 * time.Hour:       "3h ago",
		50 * time.Hour:      "2d ago",
		10 * 24 * time.Hour: "2026-11-07",
	} {
		if got := lastUsedText(now, now.Add(-age)); got != want {
			t.Errorf("%v: got %q, want %q", age, got, want)
		}
	}
}
