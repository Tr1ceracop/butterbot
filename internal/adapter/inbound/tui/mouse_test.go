package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var altM = tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt}

// cellOf finds the screen cell where text first shows, searching only
// columns from fromColumn on.
func cellOf(t *testing.T, chatModel model, text string, fromColumn int) (int, int) {
	t.Helper()
	for row, line := range strings.Split(plainView(chatModel), "\n") {
		column := 0
		for _, character := range line {
			if column >= fromColumn && strings.HasPrefix(ansi.Cut(line, column, ansi.StringWidth(line)), text) {
				return column, row
			}
			column += ansi.StringWidth(string(character))
		}
	}
	t.Fatalf("%q not on screen from column %d:\n%s", text, fromColumn, plainView(chatModel))
	return 0, 0
}

func clickAt(t *testing.T, chatModel model, column, row int) model {
	t.Helper()
	updated, cmd := chatModel.Update(tea.MouseClickMsg{X: column, Y: row, Button: tea.MouseLeft})
	return runCmd(t, updated.(model), cmd)
}

func clickOn(t *testing.T, chatModel model, text string, fromColumn int) model {
	t.Helper()
	column, row := cellOf(t, chatModel, text, fromColumn)
	return clickAt(t, chatModel, column, row)
}

func wheelAt(t *testing.T, chatModel model, column, row int, button tea.MouseButton) model {
	t.Helper()
	updated, cmd := chatModel.Update(tea.MouseWheelMsg{X: column, Y: row, Button: button})
	return runCmd(t, updated.(model), cmd)
}

func TestMouseOnByDefault(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 160)
	if chatModel.View().MouseMode != tea.MouseModeCellMotion || !chatModel.mouse {
		t.Fatal("mouse off by default")
	}
	if status := lineWith(t, plainView(chatModel), "enter send"); !strings.Contains(status, "alt+m select text") || strings.Contains(status, "mouse off") {
		t.Errorf("status %q", status)
	}
}

func TestNoMouseOptionStartsWithMouseOff(t *testing.T) {
	chatModel := newModel(context.Background(), &fakeChat{}, Options{NoMouse: true})
	if chatModel.mouse || chatModel.View().MouseMode != tea.MouseModeNone {
		t.Error("mouse on despite NoMouse")
	}
}

func TestAltMTogglesMouseMode(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), altM)
	if chatModel.View().MouseMode != tea.MouseModeNone || chatModel.mouse {
		t.Fatal("alt+m does not turn the mouse off")
	}
	status := lineWith(t, plainView(chatModel), "enter send")
	if !strings.Contains(status, "mouse off") || !strings.Contains(status, "alt+m mouse on") {
		t.Errorf("status %q", status)
	}
	group := "Edited 1 file"
	if clicked := clickOn(t, chatModel, group, 0); clicked.pane.open {
		t.Error("a click acted while the mouse is off")
	}

	chatModel, _ = press(t, chatModel, altM)
	if chatModel.View().MouseMode != tea.MouseModeCellMotion {
		t.Error("alt+m does not turn the mouse back on")
	}
	if strings.Contains(plainView(chatModel), "mouse off") {
		t.Error("status still says mouse off")
	}

	chatModel, _ = press(t, chatModel, ctrlO, altM)
	if chatModel.mouse || chatModel.View().MouseMode != tea.MouseModeNone || !chatModel.paneHasKeys() {
		t.Errorf("alt+m with the pane focused: mouse %v, pane %+v", chatModel.mouse, chatModel.pane)
	}
	lineWith(t, plainView(chatModel), "mouse off")
}

func TestClickingAGroupOpensItsFirstCall(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 100)
	chatModel = clickOn(t, chatModel, "Edited 1 file", 0)
	if !chatModel.paneHasKeys() || chatModel.pane.tab != toolsTab || chatModel.selectedCall().called.ID != "e1" {
		t.Fatalf("pane %+v, selected %v", chatModel.pane, chatModel.selectedCall())
	}

	chatModel, _ = press(t, chatModel, shiftTabKey)
	chatModel = clickOn(t, chatModel, "Ran 1 subagent", 0)
	if chatModel.selectedCall().called.ID != "a1" {
		t.Errorf("selected %s", chatModel.selectedCall().called.ID)
	}

	chatModel, _ = press(t, chatModel, shiftTabKey)
	before := chatModel.pane
	chatModel = clickOn(t, chatModel, "second answer", 0)
	if chatModel.pane.focused || chatModel.pane.selectedID != before.selectedID {
		t.Errorf("a click on text changed the pane: %+v", chatModel.pane)
	}
}

func TestClickingATurnOpensItsChanges(t *testing.T) {
	chat := changesChat()
	chatModel := sessionModel(chat, 160)
	chatModel = clickOn(t, chatModel, "turn 1 ·", 0)
	if !chatModel.paneHasKeys() || chatModel.pane.tab != changesTab || chatModel.shownTurn() != 1 || chatModel.diffPane.scope.latest {
		t.Fatalf("pane %+v, scope %+v", chatModel.pane, chatModel.diffPane.scope)
	}
	if fmt.Sprint(chat.diffRequests) != "[1]" {
		t.Errorf("requests %v", chat.diffRequests)
	}
	assertContains(t, plainView(chatModel), "turn 1 of 2", "  A y.go")
}

// scrolledModel has more groups than fit, numbered by their Bash commands.
func scrolledModel(t *testing.T, width int) model {
	t.Helper()
	chatModel := resized(newTestModel(&fakeChat{}), width, 16)
	for index := range 12 {
		id := fmt.Sprintf("c%d", index)
		chatModel = apply(chatModel,
			called(id, "Bash", map[string]any{"command": "true"}),
			finished(id),
			domain.EntryAdded{Entry: domain.AgentReply{Text: fmt.Sprintf("reply %d", index)}},
		)
	}
	return chatModel
}

func TestClickMapsThroughTheScrolledChat(t *testing.T) {
	chatModel := scrolledModel(t, 100)
	_, bottomRow := cellOf(t, chatModel, "reply 11", 0)
	for range 10 {
		if strings.Contains(plainView(chatModel), "reply 6") {
			break
		}
		chatModel = wheelAt(t, chatModel, 5, bottomRow, tea.MouseWheelUp)
	}
	if chatModel.viewport.AtBottom() {
		t.Fatal("the wheel does not scroll the chat")
	}
	view := plainView(chatModel)
	if strings.Contains(view, "reply 11") || !strings.Contains(view, "reply 6") {
		t.Fatalf("scrolled view:\n%s", view)
	}
	_, replyRow := cellOf(t, chatModel, "reply 6", 0)
	chatModel = clickAt(t, chatModel, 0, replyRow-1)
	if chatModel.selectedCall().called.ID != "c6" {
		t.Errorf("clicked the group above reply 6, selected %s", chatModel.selectedCall().called.ID)
	}

	chatModel, _ = press(t, chatModel, shiftTabKey)
	for range 10 {
		chatModel = wheelAt(t, chatModel, 5, 3, tea.MouseWheelDown)
	}
	if !chatModel.viewport.AtBottom() {
		t.Error("the wheel does not scroll back down")
	}
}

func TestSplitLayoutClicks(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 160)
	chatModel, _ = press(t, chatModel, ctrlO, shiftTabKey)
	paneColumn := chatModel.chatWidth() + 1

	chatModel = clickOn(t, chatModel, "Read 1 file", 0)
	if !chatModel.pane.focused || chatModel.selectedCall().called.ID != "r1" {
		t.Fatalf("pane %+v", chatModel.pane)
	}

	chatModel = clickOn(t, chatModel, "Bash", paneColumn)
	if chatModel.selectedCall().called.ID != "b1" {
		t.Errorf("clicked the Bash row, selected %s", chatModel.selectedCall().called.ID)
	}
	chatModel = clickOn(t, chatModel, "turn 1", paneColumn)
	if chatModel.selectedCall().called.ID != "b1" {
		t.Error("a click on a turn header changed the selection")
	}

	_, inputRow := cellOf(t, chatModel, "Message the agent", 0)
	chatModel = clickAt(t, chatModel, 3, inputRow)
	if chatModel.pane.focused {
		t.Error("a click on the input does not focus it")
	}

	_, listRow := cellOf(t, chatModel, "Bash", paneColumn)
	chatModel = wheelAt(t, chatModel, paneColumn+2, listRow, tea.MouseWheelDown)
	if chatModel.selectedCall().called.ID != "a1" {
		t.Errorf("the wheel on the list selected %s", chatModel.selectedCall().called.ID)
	}

	chatModel = clickOn(t, chatModel, "Changes", paneColumn)
	if chatModel.pane.tab != changesTab {
		t.Error("a click on the tab label does not switch tabs")
	}
}

func TestWheelScrollsTheDetail(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 160, 20),
		called("b1", "Bash", map[string]any{"command": "seq 100"}),
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "b1", Command: &domain.CommandOutput{Stdout: strings.Repeat("line\n", 99) + "last"}}},
	)
	chatModel, _ = press(t, chatModel, ctrlO)
	_, detailRow := cellOf(t, chatModel, "$ seq 100", 81)
	chatModel = wheelAt(t, chatModel, 100, detailRow, tea.MouseWheelDown)
	if chatModel.pane.detailOffset != wheelLines {
		t.Errorf("detail offset %d", chatModel.pane.detailOffset)
	}
	chatModel, _ = press(t, chatModel, enterKey)
	chatModel = wheelAt(t, chatModel, 10, 5, tea.MouseWheelDown)
	if chatModel.pane.detailOffset != 2*wheelLines {
		t.Errorf("full screen detail offset %d", chatModel.pane.detailOffset)
	}
}

func TestNarrowOverlayClicks(t *testing.T) {
	chatModel := sessionModel(&fakeChat{}, 110)
	chatModel = clickOn(t, chatModel, "Read 1 file", 0)
	if chatModel.split() || !chatModel.paneHasKeys() {
		t.Fatalf("no overlay: pane %+v", chatModel.pane)
	}
	chatModel = clickOn(t, chatModel, "Write", 0)
	if chatModel.selectedCall().called.ID != "w1" {
		t.Errorf("selected %s", chatModel.selectedCall().called.ID)
	}
}

func TestChangesTabClicks(t *testing.T) {
	chat := changesChat()
	chatModel := pressAndRun(t, resized(newTestModel(chat), 160, 40), ctrlD)
	paneColumn := chatModel.chatWidth() + 1

	chatModel = clickOn(t, chatModel, "A y.go", paneColumn)
	if chatModel.diffPane.selectedPath != "y.go" {
		t.Fatalf("selected %s", chatModel.diffPane.selectedPath)
	}
	chatModel = clickOn(t, chatModel, "api", paneColumn)
	if chatModel.diffPane.selectedPath != "y.go" {
		t.Error("a click on a repo row changed the selection")
	}

	chatModel = clickOn(t, chatModel, "M x.go", paneColumn)
	chatModel = clickOn(t, chatModel, "+more", paneColumn)
	rows := chatModel.shownRows()
	if !chatModel.diffPane.linesFocused || rows[chatModel.diffPane.cursor].Plain != "+more" {
		t.Errorf("cursor %d, focused %v", chatModel.diffPane.cursor, chatModel.diffPane.linesFocused)
	}

	_, listRow := cellOf(t, chatModel, "M x.go", paneColumn)
	chatModel = wheelAt(t, chatModel, paneColumn+3, listRow, tea.MouseWheelDown)
	if chatModel.diffPane.selectedPath != "y.go" || chatModel.diffPane.linesFocused {
		t.Errorf("the wheel on the list: %s, focused %v", chatModel.diffPane.selectedPath, chatModel.diffPane.linesFocused)
	}
}
