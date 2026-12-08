package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func dragTo(t *testing.T, chatModel model, column, row int) model {
	t.Helper()
	updated, cmd := chatModel.Update(tea.MouseMotionMsg{X: column, Y: row, Button: tea.MouseLeft})
	return runCmd(t, updated.(model), cmd)
}

func releaseAt(t *testing.T, chatModel model, column, row int) model {
	t.Helper()
	updated, cmd := chatModel.Update(tea.MouseReleaseMsg{X: column, Y: row, Button: tea.MouseLeft})
	return runCmd(t, updated.(model), cmd)
}

// moveSeparator presses on the separator at column, drags it to target
// and lets go there.
func moveSeparator(t *testing.T, chatModel model, column, target, row int) model {
	t.Helper()
	chatModel = clickAt(t, chatModel, column, row)
	if !chatModel.splitDrag.active {
		t.Fatalf("a press on column %d, row %d does not drag:\n%s", column, row, plainView(chatModel))
	}
	return releaseAt(t, dragTo(t, chatModel, target, row), target, row)
}

func assertSeparatorAt(t *testing.T, chatModel model, column, row int) {
	t.Helper()
	line := strings.Split(plainView(chatModel), "\n")[row]
	if cell := ansi.Cut(line, column, column+1); cell != "│" {
		t.Errorf("column %d of row %d is %q, not the separator: %q", column, row, cell, line)
	}
}

func TestDraggingTheChatSeparatorResizesTheSplit(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"))
	row := headerHeight + 2
	assertSeparatorAt(t, chatModel, 80, row)
	focused := chatModel.pane.focused

	chatModel = clickAt(t, chatModel, 80, row)
	chatModel = dragTo(t, chatModel, 100, row+5)
	if chatModel.chatWidth() != 100 || !chatModel.splitDrag.active {
		t.Fatalf("dragging to 100: chat width %d", chatModel.chatWidth())
	}
	assertSeparatorAt(t, chatModel, 100, row)
	chatModel = releaseAt(t, chatModel, 104, row)
	chatModel = dragTo(t, chatModel, 60, row)
	if chatModel.chatWidth() != 104 || chatModel.splitDrag.active || chatModel.pane.focused != focused {
		t.Errorf("after the release: chat width %d, dragging %v", chatModel.chatWidth(), chatModel.splitDrag.active)
	}
	assertFits(t, chatModel, 160)

	chatModel = moveSeparator(t, chatModel, 104, 3, row)
	if chatModel.chatWidth() != splitSideMinWidth {
		t.Errorf("dragged to the left edge: chat width %d", chatModel.chatWidth())
	}
	chatModel = moveSeparator(t, chatModel, splitSideMinWidth, 159, row)
	if chatModel.chatWidth() != 160-1-splitSideMinWidth || chatModel.paneWidth() != splitSideMinWidth {
		t.Errorf("dragged to the right edge: chat %d, pane %d", chatModel.chatWidth(), chatModel.paneWidth())
	}
	assertFits(t, chatModel, 160)

	chatModel = clickAt(t, clickAt(t, chatModel, 139, row), 139, row)
	if chatModel.chatWidth() != 80 || chatModel.splitDrag.active {
		t.Errorf("a double click: chat width %d, dragging %v", chatModel.chatWidth(), chatModel.splitDrag.active)
	}

	chatModel = pressAndRun(t, chatModel, letter('>'))
	if chatModel.chatWidth() != 80+splitKeyStep {
		t.Errorf("> in the pane: chat width %d", chatModel.chatWidth())
	}
	chatModel = pressAndRun(t, chatModel, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, letter('<'), letter('<'))
	if chatModel.chatWidth() != 80-splitKeyStep || chatModel.pane.focused {
		t.Errorf("< in the chat: chat width %d", chatModel.chatWidth())
	}
}

func TestChosenSplitWidthSurvivesResizes(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"))
	chatModel = moveSeparator(t, chatModel, 80, 130, headerHeight+2)
	chatModel = resized(chatModel, 145, 40)
	if chatModel.chatWidth() != 145-1-splitSideMinWidth {
		t.Errorf("narrower window: chat width %d", chatModel.chatWidth())
	}
	assertFits(t, chatModel, 145)
	chatModel = resized(chatModel, 120, 40)
	if chatModel.split() || chatModel.chatWidth() != 120 {
		t.Errorf("a window too narrow to split: chat width %d", chatModel.chatWidth())
	}
	chatModel = resized(chatModel, 160, 40)
	if chatModel.chatWidth() != 130 {
		t.Errorf("back to the first width: chat width %d", chatModel.chatWidth())
	}
}

func TestPressesOffTheSeparatorDoNotDrag(t *testing.T) {
	chatModel, _ := press(t, sessionModel(&fakeChat{}, 160), command("tooluse"))
	for _, cell := range [][2]int{{79, headerHeight + 2}, {81, headerHeight + 2}, {80, 1}} {
		chatModel = clickAt(t, chatModel, cell[0], cell[1])
		if chatModel.splitDrag.active {
			t.Errorf("a press at %v drags", cell)
		}
	}
	chatModel = dragTo(t, chatModel, 100, headerHeight+2)
	if chatModel.chatWidth() != 80 {
		t.Errorf("motion without a press moved the separator to %d", chatModel.chatWidth())
	}
	chatModel, _ = press(t, chatModel, command("mouse off"))
	chatModel = clickAt(t, chatModel, 80, headerHeight+2)
	if chatModel.splitDrag.active {
		t.Error("with the mouse off a press drags")
	}
}

func TestDraggingTheReviewSeparators(t *testing.T) {
	chatModel := pressAndRun(t, reviewModel(t, &fakeChat{}, &fakeReviewer{}, Options{}), command("review"))
	row := headerHeight + reviewHeaderHeight + 1
	sidebarWidth, _ := chatModel.reviewWidths()
	assertSeparatorAt(t, chatModel, sidebarWidth, row)
	chatModel = clickAt(t, chatModel, sidebarWidth, headerHeight+1)
	if chatModel.splitDrag.active {
		t.Error("a press on the page's header drags")
	}
	chatModel = moveSeparator(t, chatModel, sidebarWidth, 70, row)
	if width, mainWidth := chatModel.reviewWidths(); width != 70 || mainWidth != 160-70-1 {
		t.Errorf("Changes after the drag: %d | %d", width, mainWidth)
	}
	assertSeparatorAt(t, chatModel, 70, row)
	assertContains(t, plainView(chatModel), "x.go · 1 of 2")
	assertFits(t, chatModel, 160)
	chatModel = pressAndRun(t, chatModel, letter('<'))
	if width, _ := chatModel.reviewWidths(); width != 70-splitKeyStep {
		t.Errorf("< on Changes: sidebar %d", width)
	}
	chatModel = clickAt(t, clickAt(t, chatModel, 70-splitKeyStep, row), 70-splitKeyStep, row)
	if width, _ := chatModel.reviewWidths(); width != sidebarWidth {
		t.Errorf("a double click: sidebar %d", width)
	}
}

func TestDraggingTheOverviewSeparator(t *testing.T) {
	chatModel := overviewModel(t, overviewReviewer(), 160, 40)
	_, row := cellOf(t, chatModel, "▤ #12 Add x", 0)
	listWidth, _ := chatModel.overviewWidths()
	assertSeparatorAt(t, chatModel, listWidth, row)
	chatModel = moveSeparator(t, chatModel, listWidth, 90, row+1)
	if width, detailWidth := chatModel.overviewWidths(); width != 90 || detailWidth != 160-90-1 {
		t.Errorf("Overview after the drag: %d | %d", width, detailWidth)
	}
	if sidebarWidth, _ := chatModel.reviewWidths(); sidebarWidth != listWidth {
		t.Errorf("dragging the Overview's separator moved Changes' to %d", sidebarWidth)
	}
	assertSeparatorAt(t, chatModel, 90, row)
	assertOverviewRow(t, plainView(chatModel), "gina on a file gone", "gone.go:L4")
	assertFits(t, chatModel, 160)
	chatModel = pressAndRun(t, chatModel, letter('>'))
	if width, _ := chatModel.overviewWidths(); width != 90+splitKeyStep {
		t.Errorf("> on the Overview: list %d", width)
	}

	narrow := pressAndRun(t, overviewModel(t, overviewReviewer(), 90, 30), letter('<'))
	if narrow.notice == "" || narrow.splitWidths[reviewOverviewSplit] != 0 {
		t.Errorf("< on a narrow Overview: notice %q", narrow.notice)
	}
}
