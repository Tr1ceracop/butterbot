package tui

import (
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestReviewMarksTheLinesOfARange(t *testing.T) {
	reviewer := threadReviewer()
	reviewer.threads = []domain.Thread{
		{ID: "t1", Path: "x.go", Side: domain.SideNew, StartLine: 2, Line: 4, Commit: secondSHA, Comments: []domain.ThreadComment{{Author: "bob", Body: "these three"}}},
	}
	reviewer.drafts = []domain.ReviewDraft{
		{ID: "d1", Comment: domain.DraftComment{Path: "x.go", Side: domain.SideNew, StartLine: 11, Line: 12, Body: "and these"}},
	}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'))
	view := plainView(chatModel)
	assertContains(t, view, "╭─ bob · L2–4", "╭─ ✎ draft · L11–12")
	for _, text := range []string{"▐+new", "▐+more", "▐ end", "▐ a", "▐+b"} {
		assertContains(t, view, text)
	}
	for _, text := range []string{"-old", " package x"} {
		if line := lineWith(t, view, text); strings.Contains(line, "▐") {
			t.Errorf("a line outside the ranges is marked: %q", line)
		}
	}
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('s'))
	view = plainView(chatModel)
	assertContains(t, view, "╭─ bob · L2–4")
	diffStart := strings.Index(lineWith(t, view, "x.go · 1 of"), "x.go")
	for _, text := range []string{"+new", "+more", " end", "+b"} {
		line := lineWith(t, view, text)
		bar := strings.Index(line, "▐")
		if bar < 0 || strings.Count(line, "▐") != 1 || bar < diffStart+(len(line)-diffStart)/2 {
			t.Errorf("side by side, %q is not marked in the right column only: %q", text, line)
		}
	}
	if line := lineWith(t, view, "-old"); strings.Index(line, "▐") < strings.Index(line, "-old") {
		t.Errorf("the old column is marked: %q", line)
	}
	assertFits(t, chatModel, 160)
}

func TestReviewMarksAnOldSideRangeOnTheLeft(t *testing.T) {
	reviewer := threadReviewer()
	reviewer.threads = []domain.Thread{
		{ID: "t1", Path: "x.go", Side: domain.SideOld, StartLine: 1, Line: 2, Commit: secondSHA, Resolved: true, Comments: []domain.ThreadComment{{Author: "dave", Body: "fine"}}},
	}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), letter('s'))
	view := plainView(chatModel)
	assertContains(t, view, "✓ resolved · old L1–2 · dave: fine")
	for _, text := range []string{"-old", "package x"} {
		line := lineWith(t, view, text)
		if bar := strings.Index(line, "▐"); bar < 0 || bar > strings.Index(line, text) {
			t.Errorf("%q is not marked in the left column: %q", text, line)
		}
	}
	if line := lineWith(t, view, "+new"); strings.Count(line, "▐") != 1 {
		t.Errorf("the new column is marked: %q", line)
	}
}
