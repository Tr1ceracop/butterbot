package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// overviewReviewer adds to threadReviewer's threads an outdated one on
// x.go, a thread on a file gone from the diff, drafts on both sides and
// general comments.
func overviewReviewer() *fakeReviewer {
	reviewer := threadReviewer()
	reviewer.threads = append(reviewer.threads,
		domain.Thread{ID: "t4", Path: "x.go", Side: domain.SideNew, Line: 2, Commit: firstSHA, Outdated: true, Comments: []domain.ThreadComment{
			{Author: "frank", Body: "earlier"},
		}},
		domain.Thread{ID: "t5", Path: "gone.go", Side: domain.SideNew, Line: 4, Commit: secondSHA, Comments: []domain.ThreadComment{
			{Author: "gina", Body: "on a file gone"},
		}},
	)
	reviewer.drafts = []domain.ReviewDraft{
		{ID: "d1", Comment: domain.DraftComment{Path: "x.go", Side: domain.SideNew, StartLine: 2, Line: 3, Body: "split this"}},
		{ID: "d2", Comment: domain.DraftComment{Path: "x.go", Side: domain.SideOld, Line: 1, Body: "old side"}},
	}
	at := time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local)
	reviewer.general = []domain.GeneralComment{
		{ID: "g1", Verdict: "approved", Comments: []domain.ThreadComment{{Author: "alice", Body: "ship it", CreatedAt: at}}},
		{ID: "g2", Resolved: true, Comments: []domain.ThreadComment{
			{Author: "bob", Body: "a general note " + strings.Repeat("that goes on and on ", 12) + "until the end", CreatedAt: at.Add(time.Hour)},
			{Author: "carol", Body: "a reply"},
		}},
	}
	return reviewer
}

// The list's entries: the description, then the comments on files, then
// the general comments.
const (
	gonePosition = 1 + iota
	threadPosition
	outdatedPosition
	draftPosition
	oldDraftPosition
	resolvedPosition
	outdatedGonePosition
	approvedPosition
	generalPosition
)

// assertOverviewRow finds the list's row that starts with left and checks
// that location comes after it; it returns the row.
func assertOverviewRow(t *testing.T, view, left, location string) string {
	t.Helper()
	row := lineWith(t, view, left)
	if found := strings.Index(row, left); strings.Index(row[found+len(left):], location) < 0 {
		t.Errorf("the row of %q does not end at %q: %q", left, location, row)
	}
	return row
}

func assertInOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	position := 0
	for _, part := range parts {
		found := strings.Index(text[position:], part)
		if found < 0 {
			t.Fatalf("lacks %q after position %d:\n%s", part, position, text)
		}
		position += found + len(part)
	}
}

// highlighted tells whether the view's line with text is drawn reversed,
// as the list's selected row is while the list has focus.
func highlighted(t *testing.T, chatModel model, text string) bool {
	t.Helper()
	for line := range strings.SplitSeq(chatModel.View().Content, "\n") {
		if strings.Contains(stripANSI(line), text) {
			return strings.Contains(line, "\x1b[7m")
		}
	}
	t.Fatalf("no line with %q:\n%s", text, plainView(chatModel))
	return false
}

func overviewModel(t *testing.T, reviewer *fakeReviewer, width, height int) model {
	t.Helper()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	return pressAndRun(t, resized(chatModel, width, height), command("review"))
}

func selectEntry(t *testing.T, chatModel model, position int) model {
	t.Helper()
	chatModel = pressAndRun(t, chatModel, letter('g'))
	for range position {
		chatModel = pressAndRun(t, chatModel, letter('j'))
	}
	return chatModel
}

func TestReviewTabsDefaultToOverviewWithAMergeRequest(t *testing.T) {
	chatModel := reviewModel(t, &fakeChat{}, threadReviewer(), Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	view := plainView(chatModel)
	assertContains(t, view, "1 Overview · 3 comments", "2 Changes · 2 files · ◆2", "▤ #12 Add x", "Why x matters.")
	assertContains(t, statusLine(t, chatModel), "j/k select", "tab detail", "2 changes", "S submit")
	if strings.Contains(view, "Files (2)") {
		t.Error("the Overview shows the sidebar")
	}
	chatModel = pressAndRun(t, chatModel, letter('2'))
	assertContains(t, plainView(chatModel), "Files (2)", "@@ -1,3 +1,4 @@")
	assertContains(t, statusLine(t, chatModel), "1 overview")
	chatModel = pressAndRun(t, chatModel, letter('1'))
	if chatModel.reviewPage.tab != reviewOverviewTab {
		t.Error("1 did not show the Overview")
	}

	chatModel = reviewModel(t, &fakeChat{}, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	if chatModel.reviewPage.tab != reviewChangesTab {
		t.Fatal("without a merge request the page opens on Changes")
	}
	chatModel = pressAndRun(t, chatModel, letter('1'))
	view = plainView(chatModel)
	assertInOrder(t, view, "1 Overview", "▤ feat/x → origin/main", "no MR features: no forge remote", "Commits (2)", "1111111 add y", "2222222 change x")
	assertFits(t, chatModel, 160)
	chatModel = pressAndRun(t, chatModel, letter('j'), enterKey, letter('e'))
	if page := chatModel.reviewPage; page.tab != reviewOverviewTab || page.selection.active() || page.overviewItem != 0 {
		t.Error("keys on an Overview without comments did something")
	}
}

func TestReviewTabAfterThePicker(t *testing.T) {
	chatModel := reviewModel(t, &fakeChat{}, candidateReviewer(), Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), escKey)
	if chatModel.reviewPage.tab != reviewChangesTab {
		t.Error("reviewing without an MR is not on Changes")
	}
	chatModel = pressAndRun(t, chatModel, letter('M'), enterKey)
	if _, known := chatModel.reviewPage.mergeRequest(); !known || chatModel.reviewPage.tab != reviewOverviewTab {
		t.Error("choosing an MR does not show its Overview")
	}
}

func TestReviewOverviewListsOneRowPerEntry(t *testing.T) {
	chatModel := overviewModel(t, overviewReviewer(), 160, 40)
	view := plainView(chatModel)
	assertContains(t, view, "1 Overview · 7 comments · 2 drafts", "#12 Add x · @alice · open · feat/x → main")
	assertInOrder(t, view,
		"▤ #12 Add x",
		"gina on a file gone", "gone.go:L4",
		"bob looks odd (+1)", "x.go:L2",
		"outdated frank earlier", "x.go:L2",
		"✎ split this", "x.go:L2–3",
		"✎ old side", "x.go:old L1",
		"✓ dave fine now (+1)", "x.go:old L2",
		"outdated erin was wrong", "y.go:L9",
		"✓ approved alice ship it", "general",
		"✓ bob a general note", "general",
	)
	listWidth, _ := chatModel.overviewWidths()
	for left, location := range map[string]string{"gina on a file gone": "gone.go:L4", "✎ split this": "x.go:L2–3", "✓ approved alice": "general"} {
		row := []rune(assertOverviewRow(t, view, left, location))[:listWidth]
		if !strings.HasSuffix(string(row), location) {
			t.Errorf("%s is not at the end of the list's row: %q", location, string(row))
		}
	}
	row := lineWith(t, view, "✓ bob a general note")
	if listRow := string([]rune(row)[:listWidth]); strings.Contains(row, "until the end") || !strings.Contains(listRow, "on… (+1) general") {
		t.Errorf("a long row is not cut to the list, keeping its location: %q", row)
	}
	if !highlighted(t, chatModel, "▤ #12 Add x") || highlighted(t, chatModel, "gone.go:L4") {
		t.Error("the first entry is not the highlighted one")
	}
	assertInOrder(t, view, "#12 Add x", "@alice · open · feat/x → main", "Why x matters.")
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('j'))
	if !highlighted(t, chatModel, "gone.go:L4") || highlighted(t, chatModel, "▤ #12 Add x") {
		t.Error("j did not move the highlight")
	}
	chatModel = pressAndRun(t, chatModel, letter('G'))
	if chatModel.reviewPage.overviewItem != generalPosition {
		t.Errorf("G selected %d", chatModel.reviewPage.overviewItem)
	}
	chatModel = pressAndRun(t, chatModel, letter('g'))
	if chatModel.reviewPage.overviewItem != 0 {
		t.Errorf("g selected %d", chatModel.reviewPage.overviewItem)
	}
}

func TestReviewOverviewDetailOfEachEntry(t *testing.T) {
	chatModel := overviewModel(t, overviewReviewer(), 160, 60)
	detail := func(position int) string {
		t.Helper()
		chatModel = selectEntry(t, chatModel, position)
		return plainView(chatModel)
	}

	view := detail(gonePosition)
	assertInOrder(t, view, "gone.go · L4", "lines no longer in the diff", "gina", "on a file gone")

	view = detail(threadPosition)
	assertInOrder(t, view, "x.go · L2", "@@ -1,3 +1,4 @@", "package x", "-old", "▐+new", "+more", "end", "┄┄┄", "@@ -10,1 +11,2 @@", "a", "+b", "╭─ bob", "looks odd", "╰", "  ╭─ carol", "agreed")
	if strings.Contains(lineWith(t, view, "-old"), "▐") || strings.Contains(lineWith(t, view, "+more"), "▐") {
		t.Error("lines the thread is not on are marked")
	}
	assertContains(t, statusLine(t, chatModel), "enter show in diff")

	view = detail(outdatedPosition)
	assertInOrder(t, view, "x.go · L2", "outdated: these lines may have changed since", "▐+new", "╭─ frank · outdated", "earlier")

	view = detail(draftPosition)
	assertInOrder(t, view, "x.go · L2–3", "▐+new", "▐+more", "╭─ ✎ draft ─", "│ split this", "╰")
	assertContains(t, statusLine(t, chatModel), "E edit draft", "X delete draft")

	view = detail(oldDraftPosition)
	assertInOrder(t, view, "x.go · old L1", "▐ package x", "✎ draft", "old side")

	view = detail(resolvedPosition)
	assertInOrder(t, view, "x.go · old L2", "▐-old", "╭─ dave · ✓ resolved", "fine now", "╭─ bob", "ok")

	view = detail(outdatedGonePosition)
	assertInOrder(t, view, "y.go · L9", "lines no longer in the diff", "╭─ erin · outdated", "was wrong")

	view = detail(approvedPosition)
	assertInOrder(t, view, "general comment", "╭─ alice · 2026-11-29 10:00 · ✓ approved", "│ ship it")

	view = detail(generalPosition)
	assertInOrder(t, view, "general comment", "╭─ bob · 2026-11-29 11:00 · ✓ resolved", "a general note", "until the end", "  ╭─ carol", "a reply")
	if strings.Contains(lineWith(t, view, "│ a general note"), "until the end") {
		t.Error("a long body is not wrapped")
	}
	assertFits(t, chatModel, 160)
}

// longReviewer has one thread on lines 14–16 of a file of 30 lines, one of
// them changed.
func longReviewer() *fakeReviewer {
	reviewer := threadReviewer()
	var lines []domain.DiffLine
	for number := 1; number <= 30; number++ {
		if number == 15 {
			lines = append(lines, removedLine(15, "was15"), addedLine(15, "line15"))
			continue
		}
		lines = append(lines, contextLine(number, number, fmt.Sprintf("line%02d", number)))
	}
	long := domain.FileDiff{Repo: "api", OldPath: "long.go", NewPath: "long.go", Hunks: []domain.Hunk{{OldStart: 1, OldLines: 30, NewStart: 1, NewLines: 30, Lines: lines}}}
	rendered := renderedOf(secondSHA, long)
	reviewer.allChanges = &rendered
	reviewer.threads = []domain.Thread{{ID: "t1", Path: "long.go", Side: domain.SideNew, StartLine: 14, Line: 16, Commit: secondSHA, Comments: []domain.ThreadComment{{Author: "bob", Body: "these three"}}}}
	return reviewer
}

func TestReviewOverviewExcerptShowsFiveLinesAround(t *testing.T) {
	chatModel := selectEntry(t, overviewModel(t, longReviewer(), 160, 40), 1)
	view := plainView(chatModel)
	assertInOrder(t, view, "long.go · L14–16", "@@ -1,30 +1,30 @@", " line09", "▐ line14", "-was15", "▐+line15", "▐ line16", " line21", "bob", "these three")
	for _, outside := range []string{"line08", "line22"} {
		if strings.Contains(view, outside) {
			t.Errorf("the excerpt shows %s", outside)
		}
	}
	if strings.Contains(lineWith(t, view, "-was15"), "▐") {
		t.Error("the old side's line is marked for a comment on the new side")
	}
	if strings.Contains(view, "┄┄┄") {
		t.Error("a separator in an excerpt of one hunk")
	}
}

func TestReviewOverviewOutdatedShowsTheStoredHunk(t *testing.T) {
	reviewer := overviewReviewer()
	var hunk strings.Builder
	hunk.WriteString("@@ -0,0 +1,12 @@")
	for number := 1; number <= 12; number++ {
		fmt.Fprintf(&hunk, "\n+row%02d", number)
	}
	reviewer.threads[2].Hunk = hunk.String()
	chatModel := selectEntry(t, overviewModel(t, reviewer, 160, 40), outdatedGonePosition)
	view := plainView(chatModel)
	assertInOrder(t, view, "y.go · L9", "old state, as the forge stored it", "+row04", "▐+row09", "+row12", "erin", "was wrong")
	for _, outside := range []string{"row03", "lines no longer in the diff"} {
		if strings.Contains(view, outside) {
			t.Errorf("the stored hunk shows %q", outside)
		}
	}

	if got := storedHunkExcerpt("@@ -1,3 +1,3 @@\n a\n-b\n+c", domain.SideOld, 0, 40, threadMark, 40); len(got) != 4 {
		t.Errorf("a hunk without the comment's line shows %d rows, want its end", len(got))
	}
}

func TestReviewOverviewWaitsForTheDiff(t *testing.T) {
	chatModel := selectEntry(t, overviewModel(t, overviewReviewer(), 160, 40), threadPosition)
	page := chatModel.reviewPage
	page.diffs[""] = &reviewDiff{pending: true}
	view := plainView(chatModel)
	assertInOrder(t, view, "x.go · L2", "loading diff…", "bob", "looks odd")
	if strings.Contains(view, "+new") {
		t.Error("the excerpt shows while the diff loads")
	}
	updated, _ := chatModel.Update(reviewDiffLoadedMsg{review: page.review, diff: renderedOf(secondSHA, xGo, yGo)})
	chatModel = updated.(model)
	view = plainView(chatModel)
	assertContains(t, view, "▐+new")
	if strings.Contains(view, "loading diff…") {
		t.Error("the loaded diff did not replace the note")
	}
}

func TestReviewOverviewLoadsAllChangesOnACommit(t *testing.T) {
	chatModel := reviewModel(t, &fakeChat{}, overviewReviewer(), Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), letter(']'), letter('1'))
	chatModel.reviewPage.diffs = map[string]*reviewDiff{}
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'))
	if _, requested := chatModel.reviewPage.diffs[""]; !requested {
		t.Fatal("the Overview on a commit did not load All changes")
	}
	assertContains(t, plainView(chatModel), "▐+new")
}

func TestReviewOverviewEnterShowsTheCommentInChanges(t *testing.T) {
	chatModel := reviewModel(t, &fakeChat{}, overviewReviewer(), Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), letter(']'), letter('1'))

	chatModel = pressAndRun(t, chatModel, enterKey)
	if chatModel.reviewPage.tab != reviewOverviewTab || chatModel.notice != "the description is on no line" {
		t.Errorf("the description: notice %q", chatModel.notice)
	}
	chatModel = pressAndRun(t, chatModel, letter('j'), enterKey)
	if page := chatModel.reviewPage; page.tab != reviewOverviewTab || chatModel.notice != "gone.go is not in the diff any more" {
		t.Errorf("a vanished file: tab %d, notice %q", page.tab, chatModel.notice)
	}

	chatModel = pressAndRun(t, chatModel, letter('j'), enterKey)
	page := chatModel.reviewPage
	rows, file := page.shownRows()
	if page.tab != reviewChangesTab || page.commit != "" || file.Path() != "x.go" || !page.diffFocused || rows[page.cursor].Plain != "+new" {
		t.Fatalf("enter: tab %d, range %q, file %s, cursor on %q", page.tab, page.commit, file.Path(), rows[page.cursor].Plain)
	}
	if chatModel.notice != "" {
		t.Errorf("notice %q on a current thread", chatModel.notice)
	}
	view := plainView(chatModel)
	assertContains(t, view, "all changes", "▸ All changes")
	assertContains(t, lineWith(t, view, "  M x.go"), "◆2")

	chatModel = pressAndRun(t, chatModel, letter('1'), letter('G'), letter('k'), letter('k'), enterKey)
	page = chatModel.reviewPage
	rows, file = page.shownRows()
	if page.tab != reviewChangesTab || file.Path() != "y.go" || rows[page.cursor].Plain != "+hello" || chatModel.notice != "outdated: lines may have moved" {
		t.Errorf("an outdated thread: file %s, cursor on %q, notice %q", file.Path(), rows[page.cursor].Plain, chatModel.notice)
	}

	chatModel = pressAndRun(t, chatModel, letter('1'), letter('G'), enterKey)
	if chatModel.reviewPage.tab != reviewOverviewTab || chatModel.notice != "a general comment is on no line" {
		t.Errorf("a general comment: notice %q", chatModel.notice)
	}
}

func TestReviewOverviewEditsAndDeletesDrafts(t *testing.T) {
	reviewer := overviewReviewer()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('E'))
	if chatModel.notice != "E and X work on your drafts (✎ draft) and draft replies (✎+)" || chatModel.reviewPage.selection.active() {
		t.Errorf("E on the description: notice %q", chatModel.notice)
	}
	chatModel = selectEntry(t, chatModel, draftPosition)
	chatModel = pressAndRun(t, chatModel, letter('E'))
	if chatModel.commentInput.Value() != "split this" || chatModel.reviewPage.tab != reviewOverviewTab {
		t.Fatalf("editor holds %q", chatModel.commentInput.Value())
	}
	view := plainView(chatModel)
	assertInOrder(t, view, "✎ draft", "│ split this", "edit MR draft on x.go:2-3")
	assertContains(t, statusLine(t, chatModel), "esc normal")
	assertFits(t, chatModel, 160)
	chatModel = typeText(t, chatModel, " please")
	chatModel = pressAndRun(t, chatModel, enterKey)
	want := domain.DraftComment{Path: "x.go", Side: domain.SideNew, StartLine: 2, Line: 3, Body: "split this please"}
	if reviewer.drafts[0].Comment != want || chatModel.reviewPage.selection.active() || chatModel.reviewPage.tab != reviewOverviewTab {
		t.Fatalf("after editing %+v, notice %q", reviewer.drafts, chatModel.notice)
	}
	assertContains(t, plainView(chatModel), "│ split this please")
	assertOverviewRow(t, plainView(chatModel), "✎ split this please", "x.go:L2–3")

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('X'))
	if len(reviewer.drafts) != 1 || reviewer.drafts[0].ID != "d1" || chatModel.notice != "draft on x.go:-1 deleted" {
		t.Errorf("X left %+v, notice %q", reviewer.drafts, chatModel.notice)
	}
	if strings.Contains(plainView(chatModel), "x.go:old L1") {
		t.Error("the deleted draft still shows")
	}

	reviewer.mergeRequest.HeadSHA = firstSHA
	chatModel = pressAndRun(t, chatModel, letter('r'))
	chatModel = pressAndRun(t, selectEntry(t, chatModel, draftPosition), letter('E'))
	if chatModel.reviewPage.selection.active() || !strings.HasPrefix(chatModel.notice, "no MR drafts: ") {
		t.Errorf("E off the MR's head: notice %q", chatModel.notice)
	}
	assertContains(t, plainView(chatModel), "⚠ new drafts are blocked until the checkout is at the MR's head")
}

func TestReviewOverviewScrollsTheDetail(t *testing.T) {
	reviewer := overviewReviewer()
	reviewer.general[1].Comments[0].Body += strings.Repeat("\n\nmore", 8)
	chatModel := pressAndRun(t, overviewModel(t, reviewer, 160, 16), letter('G'))
	offset := func() int { return chatModel.reviewPage.overviewDetailOffset }
	ctrlD := tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
	ctrlU := tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	chatModel = pressAndRun(t, chatModel, ctrlD)
	if offset() == 0 || chatModel.reviewPage.overviewItem != generalPosition {
		t.Fatalf("ctrl+d: offset %d, item %d", offset(), chatModel.reviewPage.overviewItem)
	}
	assertContains(t, plainView(chatModel), "until the end")
	chatModel = pressAndRun(t, chatModel, ctrlU)
	if offset() != 0 {
		t.Errorf("ctrl+u: offset %d", offset())
	}

	chatModel = pressAndRun(t, chatModel, tea.KeyPressMsg{Code: tea.KeyTab})
	assertContains(t, statusLine(t, chatModel), "j/k scroll", "esc list")
	if highlighted(t, chatModel, "✓ bob a general note") {
		t.Error("the list's row stays highlighted while the detail has focus")
	}
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'))
	if offset() != 2 || chatModel.reviewPage.overviewItem != generalPosition {
		t.Errorf("j in the detail: offset %d, item %d", offset(), chatModel.reviewPage.overviewItem)
	}
	chatModel = pressAndRun(t, chatModel, letter('G'))
	bottom := offset()
	chatModel = pressAndRun(t, chatModel, letter('j'))
	if bottom <= 2 || offset() != bottom {
		t.Errorf("G: offset %d, then %d", bottom, offset())
	}
	assertContains(t, plainView(chatModel), "a reply")
	chatModel = pressAndRun(t, chatModel, letter('g'), escKey)
	if offset() != 0 || chatModel.reviewPage.overviewDetailFocused || !chatModel.reviewPage.open {
		t.Errorf("g, esc: offset %d, focused %v", offset(), chatModel.reviewPage.overviewDetailFocused)
	}

	chatModel = wheelAt(t, chatModel, 120, 10, tea.MouseWheelDown)
	if offset() != wheelLines || chatModel.reviewPage.overviewItem != generalPosition {
		t.Errorf("wheel over the detail: offset %d, item %d", offset(), chatModel.reviewPage.overviewItem)
	}
	chatModel = wheelAt(t, chatModel, 5, 10, tea.MouseWheelUp)
	if offset() != 0 || chatModel.reviewPage.overviewItem != approvedPosition {
		t.Errorf("wheel over the list: offset %d, item %d", offset(), chatModel.reviewPage.overviewItem)
	}
	assertFits(t, chatModel, 160)
}

func TestReviewOverviewPagesTheDetailOrTheDrawerByFocus(t *testing.T) {
	reviewer := overviewReviewer()
	reviewer.general[1].Comments[0].Body += strings.Repeat("\n\nmore", 8)
	chatModel := pressAndRun(t, overviewModel(t, reviewer, 160, 30), letter('G'), letter('a'))
	offset := func() int { return chatModel.reviewPage.overviewDetailOffset }
	ctrlD := tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
	status := statusLine(t, chatModel)
	if !strings.Contains(status, "ctrl+u/d scroll agent") || strings.Contains(status, "ctrl+d/u scroll") {
		t.Errorf("list with the drawer open: status %q", status)
	}
	chatModel = pressAndRun(t, chatModel, ctrlD)
	if offset() != 0 {
		t.Errorf("ctrl+d in the list with the drawer open scrolled the detail to %d", offset())
	}

	chatModel = pressAndRun(t, chatModel, tea.KeyPressMsg{Code: tea.KeyTab})
	status = statusLine(t, chatModel)
	if !strings.Contains(status, "ctrl+d/u page") || strings.Contains(status, "scroll agent") {
		t.Errorf("detail with the drawer open: status %q", status)
	}
	chatModel = pressAndRun(t, chatModel, ctrlD)
	if offset() == 0 {
		t.Error("ctrl+d in the focused detail did not page it")
	}
}

func TestReviewOverviewOnANarrowPage(t *testing.T) {
	chatModel := overviewModel(t, overviewReviewer(), 90, 30)
	view := plainView(chatModel)
	assertContains(t, view, "▤ #12 Add x")
	assertOverviewRow(t, view, "gina on a file gone", "gone.go:L4")
	if strings.Contains(view, "Why x matters.") {
		t.Error("a narrow page shows list and detail")
	}
	assertFits(t, chatModel, 90)
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'), tea.KeyPressMsg{Code: tea.KeyTab})
	view = plainView(chatModel)
	assertContains(t, view, "x.go · L2", "▐+new", "looks odd")
	if strings.Contains(view, "gone.go:L4") {
		t.Error("the detail does not cover the list")
	}
	assertFits(t, chatModel, 90)
	chatModel = pressAndRun(t, chatModel, escKey)
	assertOverviewRow(t, plainView(chatModel), "gina on a file gone", "gone.go:L4")
}

func TestOverviewRowKeepsTheLineRange(t *testing.T) {
	content := overviewRowContent{
		lead:  []rowPart{{"bob", lipgloss.NewStyle()}},
		body:  rowPart{"a long body that goes on", lipgloss.NewStyle()},
		trail: []rowPart{{"(+2)", dimStyle}},
		path:  "internal/core/domain/disposal.go",
		lines: "L111–114",
	}
	for room, want := range map[int][2]string{
		80: {"bob a long body that goes on (+2)", "internal/core/domain/disposal.go:L111–114"},
		70: {"bob a long body that g… (+2)", "internal/core/domain/disposal.go:L111–114"},
		60: {"bob a long body tha… (+2)", "…/core/domain/disposal.go:L111–114"},
		50: {"bob a long body that … (+2)", "…/disposal.go:L111–114"},
		40: {"bob (+2)", "…/domain/disposal.go:L111–114"},
		20: {"bob (+2)", "…o:L111–114"},
		12: {"", "…:L111–114"},
	} {
		left, _, location := content.arrange(room)
		if left != want[0] || location != want[1] {
			t.Errorf("room %d: %q … %q, want %q … %q", room, left, location, want[0], want[1])
		}
		if left != "" && lipgloss.Width(left)+1+lipgloss.Width(location) > room {
			t.Errorf("room %d: %q … %q does not fit", room, left, location)
		}
	}
}
