package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestCommentFrame(t *testing.T) {
	at := time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local)
	lines := commentFrame(commentTitle("bob", at, dimStyle.Render("L2–4")), "first\n\nsecond", 40, commentBorderStyle)
	plain := make([]string, len(lines))
	for index, line := range lines {
		plain[index] = stripANSI(line)
		if width := lipgloss.Width(line); width != 40 {
			t.Errorf("line %d is %d wide: %q", index, width, plain[index])
		}
	}
	if !strings.HasPrefix(plain[0], "╭─ bob · 2026-11-29 10:00 · L2–4 ─") || !strings.HasSuffix(plain[0], "─╮") {
		t.Errorf("top border %q", plain[0])
	}
	if last := plain[len(plain)-1]; last != "╰"+strings.Repeat("─", 38)+"╯" {
		t.Errorf("bottom border %q", last)
	}
	body := plain[1 : len(plain)-1]
	for _, line := range body {
		if !strings.HasPrefix(line, "│ ") || !strings.HasSuffix(line, " │") {
			t.Errorf("body line %q is not framed", line)
		}
	}
	assertInOrder(t, strings.Join(body, "\n"), "│ first", "│ second")

	long := commentFrame(commentTitle(strings.Repeat("x", 60), time.Time{}), "body", 30, commentBorderStyle)
	if top := stripANSI(long[0]); lipgloss.Width(long[0]) != 30 || !strings.Contains(top, "…") || !strings.HasSuffix(top, "─╮") {
		t.Errorf("a long title: %q", top)
	}
	for _, line := range commentFrame("bob", "body", 6, commentBorderStyle) {
		if lipgloss.Width(line) > 6 || strings.ContainsAny(line, "╭╰") {
			t.Errorf("a frame too narrow for its border: %q", line)
		}
	}
}

// framedReviewer has a thread of a long comment and a reply on +new, and a
// draft on +more.
func framedReviewer() *fakeReviewer {
	reviewer := threadReviewer()
	reviewer.threads = []domain.Thread{
		{ID: "t1", Path: "x.go", Side: domain.SideNew, Line: 2, Commit: secondSHA, Comments: []domain.ThreadComment{
			{Author: "bob", Body: "looks odd\n\n" + strings.Repeat("and more ", 30) + "end of bob"}, {Author: "carol", Body: "agreed"},
		}},
	}
	reviewer.drafts = []domain.ReviewDraft{{ID: "d1", Comment: domain.DraftComment{Path: "x.go", Side: domain.SideNew, Line: 3, Body: "mine"}}}
	return reviewer
}

// columnOf is the cell where text starts on the view's line with it.
func columnOf(t *testing.T, view, text string) int {
	t.Helper()
	line := lineWith(t, view, text)
	return ansi.StringWidth(line[:strings.Index(line, text)])
}

func TestReviewDrawsCommentsInFramesInTheDiff(t *testing.T) {
	chatModel := pressAndRun(t, reviewModel(t, &fakeChat{}, framedReviewer(), Options{}), command("review"), letter('2'))
	view := plainView(chatModel)
	assertInOrder(t, view, "+new", "╭─ bob ─", "│ looks odd", "end of bob", "╰─", "╭─ carol ─", "│ agreed", "╰─", "+more", "╭─ ✎ draft ─", "│ mine", "╰─", " end")
	opener, reply := columnOf(t, view, "╭─ bob"), columnOf(t, view, "╭─ carol")
	if reply != opener+replyIndent || columnOf(t, view, "╭─ ✎ draft") != opener {
		t.Errorf("frames at columns %d, reply %d", opener, reply)
	}
	for _, text := range []string{"╭─ bob", "╭─ carol", "╭─ ✎ draft"} {
		if line := strings.TrimRight(lineWith(t, view, text), " "); !strings.HasSuffix(line, "╮") || ansi.StringWidth(line) != 160 {
			t.Errorf("%s's frame does not end at the diff's edge: %q", text, line)
		}
	}
	raw := chatModel.View().Content
	assertContains(t, rawLineWith(t, raw, "✎ draft"), warningStyle.Render("╭─ "))
	assertContains(t, rawLineWith(t, raw, "─ bob"), commentBorderStyle.Render("╭─ "))
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('s'))
	view = plainView(chatModel)
	diffStart := columnOf(t, view, "x.go · 1 of")
	rightColumn := diffStart + (160-diffStart)/2
	for _, text := range []string{"╭─ bob", "╭─ carol", "╭─ ✎ draft", "│ looks odd"} {
		if column := columnOf(t, view, text); column < rightColumn {
			t.Errorf("side by side, %s starts at %d, left of the new column at %d", text, column, rightColumn)
		}
	}
	if line := strings.TrimRight(lineWith(t, view, "╭─ bob"), " "); !strings.HasSuffix(line, "╮") || ansi.StringWidth(line) != 160 {
		t.Errorf("side by side, the frame overflows its column: %q", line)
	}
	assertFits(t, chatModel, 160)
}

func rawLineWith(t *testing.T, raw, text string) string {
	t.Helper()
	for line := range strings.SplitSeq(raw, "\n") {
		if strings.Contains(stripANSI(line), text) {
			return line
		}
	}
	t.Fatalf("no line with %q", text)
	return ""
}

func TestFramesKeepTheDiffsLinesInStep(t *testing.T) {
	chatModel := pressAndRun(t, reviewModel(t, &fakeChat{}, framedReviewer(), Options{}), command("review"), letter('2'), enterKey, letter('j'))
	rows, _ := chatModel.reviewPage.shownRows()
	cursorText := func() string { return rows[chatModel.reviewPage.cursor].Plain }
	if cursorText() != "+new" {
		t.Fatalf("the cursor starts on %q", cursorText())
	}
	chatModel = pressAndRun(t, chatModel, letter('j'))
	if cursorText() != "+more" {
		t.Errorf("j stepped from +new onto %q: frame lines are not rows", cursorText())
	}
	chatModel = pressAndRun(t, chatModel, letter('k'), letter('v'), letter('j'))
	view := plainView(chatModel)
	for _, text := range []string{"+new", "+more"} {
		if !strings.Contains(lineWith(t, view, text), "┃") {
			t.Errorf("%s is not selected", text)
		}
	}
	for _, text := range []string{"╭─ bob", "│ looks odd", "╭─ carol", "╭─ ✎ draft"} {
		if strings.Contains(lineWith(t, view, text), "┃") {
			t.Errorf("the frame line %q is marked selected", text)
		}
	}
	chatModel = pressAndRun(t, chatModel, letter('c'))
	assertInOrder(t, plainView(chatModel), "+more", "comment on", "╰", "╭─ ✎ draft", "│ mine")
	assertFits(t, chatModel, 160)
}

func TestFramesScrollWithTheCursor(t *testing.T) {
	reviewer := framedReviewer()
	reviewer.threads[0].Comments[0].Body = strings.Repeat("line\n\n", 30) + "end of bob"
	chatModel := pressAndRun(t, reviewModel(t, &fakeChat{}, reviewer, Options{}), command("review"), letter('2'), enterKey)
	chatModel = resized(chatModel, 160, 24)
	rows, _ := chatModel.reviewPage.shownRows()
	visible := func(text string) bool {
		return slices.ContainsFunc(strings.Split(plainView(chatModel), "\n"), func(line string) bool { return strings.Contains(line, text) })
	}
	chatModel = pressAndRun(t, chatModel, letter('G'))
	if rows[chatModel.reviewPage.cursor].Plain != "+b" || !visible("+b") {
		t.Errorf("G: cursor on %q, +b on screen %v", rows[chatModel.reviewPage.cursor].Plain, visible("+b"))
	}
	chatModel = pressAndRun(t, chatModel, letter('g'), letter('j'), letter('j'), letter('j'))
	if got := rows[chatModel.reviewPage.cursor].Plain; got != "+new" || !visible("+new") {
		t.Errorf("cursor on %q, +new on screen %v", got, visible("+new"))
	}
	layout := chatModel.reviewLayout()
	position := layout.position(chatModel.reviewPage.cursor)
	if offset := chatModel.reviewPage.offset; position < offset || position >= offset+chatModel.reviewRowsHeight() {
		t.Errorf("cursor's line %d outside the window from %d", position, offset)
	}
	chatModel = pressAndRun(t, chatModel, letter('j'))
	if got := rows[chatModel.reviewPage.cursor].Plain; got != "+more" || !visible("+more") {
		t.Errorf("j past the long thread: cursor on %q, on screen %v", got, visible("+more"))
	}
	assertFits(t, chatModel, 160)
}

func TestOverviewDetailEndsWithTheLastFrame(t *testing.T) {
	chatModel := pressAndRun(t, selectEntry(t, overviewModel(t, framedReviewer(), 160, 20), 1), letter('l'), letter('G'))
	lines := strings.Split(plainView(chatModel), "\n")
	last := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "│ agreed") })
	if last < 0 || last+1 >= len(lines) || !strings.Contains(lines[last+1], "╰") {
		t.Errorf("G in the detail does not reach the reply's bottom border:\n%s", strings.Join(lines, "\n"))
	}
	assertFits(t, chatModel, 160)
}
