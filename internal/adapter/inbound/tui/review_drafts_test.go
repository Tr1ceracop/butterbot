package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func statusLine(t *testing.T, chatModel model) string {
	t.Helper()
	lines := strings.Split(plainView(chatModel), "\n")
	return lines[len(lines)-1]
}

func TestReviewDraftsAreAddedEditedAndDeleted(t *testing.T) {
	reviewer := threadReviewer()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey)
	assertContains(t, statusLine(t, chatModel), "c ask agent", "m MR draft", "S submit")

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('v'), letter('j'), letter('m'))
	assertContains(t, plainView(chatModel), "MR draft on x.go:2-3", "INSERT")
	chatModel = typeText(t, chatModel, "split this")
	assertContains(t, statusLine(t, chatModel), "enter save draft")
	chatModel = pressAndRun(t, chatModel, enterKey)
	want := domain.DraftComment{Path: "x.go", Side: domain.SideNew, StartLine: 2, Line: 3, Body: "split this"}
	if len(reviewer.drafts) != 1 || reviewer.drafts[0].Comment != want {
		t.Fatalf("drafts %+v", reviewer.drafts)
	}
	view := plainView(chatModel)
	assertContains(t, view, "draft saved · 1 draft", "· 1 draft")
	if strings.Contains(view, "Drafts (") {
		t.Error("the sidebar lists drafts")
	}
	afterMore := view[strings.Index(view, "+more"):]
	assertContains(t, afterMore, "╭─ ✎ draft · L2–3", "│ split this")
	assertContains(t, statusLine(t, chatModel), "E edit draft", "X delete draft")
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('E'))
	if chatModel.commentInput.Value() != "split this" {
		t.Errorf("editor holds %q", chatModel.commentInput.Value())
	}
	assertContains(t, plainView(chatModel), "edit MR draft on x.go:2-3")
	chatModel = typeText(t, chatModel, " please")
	chatModel, saving := press(t, chatModel, enterKey)
	assertContains(t, lineWith(t, plainView(chatModel), "#12 Add x"), "· 1 draft", "saving draft…")
	chatModel = pressAndRun(t, chatModel, letter('X'))
	if chatModel.notice != "wait: saving draft…" || !chatModel.reviewPage.selection.composing {
		t.Errorf("a key while saving: notice %q", chatModel.notice)
	}
	chatModel = runCmd(t, chatModel, saving)
	if len(reviewer.drafts) != 1 || reviewer.drafts[0].ID != "d1" || reviewer.drafts[0].Comment.Body != "split this please" {
		t.Fatalf("after editing %+v", reviewer.drafts)
	}

	chatModel = pressAndRun(t, chatModel, letter('s'))
	if line := lineWith(t, plainView(chatModel), "│ split this please"); strings.Index(line, "split this please") < 60 {
		t.Errorf("a new-side draft is not under the right column: %q", line)
	}
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('s'), letter('1'), letter('g'), letter('j'), letter('j'))
	assertContains(t, statusLine(t, chatModel), "enter show in diff", "E edit draft", "X delete draft")
	chatModel = pressAndRun(t, chatModel, enterKey)
	page := chatModel.reviewPage
	rows, _ := page.shownRows()
	if page.tab != reviewChangesTab || !page.diffFocused || rows[page.cursor].Plain != "+more" {
		t.Errorf("enter on the draft put the cursor on %q", rows[page.cursor].Plain)
	}
	chatModel = pressAndRun(t, chatModel, letter('1'), letter('X'))
	view = plainView(chatModel)
	if len(reviewer.drafts) != 0 || strings.Contains(view, "✎") {
		t.Errorf("X left %+v", reviewer.drafts)
	}
	assertContains(t, view, "draft on x.go:2-3 deleted")
}

func TestReviewDraftsAreRefusedOffTheMergeRequestsHead(t *testing.T) {
	cases := map[domain.HeadRelation]string{
		domain.HeadAhead:      "local HEAD ahead of the MR (pushed: 1111111)",
		domain.HeadBehind:     "MR is 3 commits ahead of your checkout (pushed: 1111111)",
		domain.HeadDiverged:   "MR diverged from your checkout (pushed: 1111111)",
		domain.HeadNotFetched: "MR head not fetched (pushed: 1111111)",
	}
	for relation, warning := range cases {
		reviewer := threadReviewer()
		reviewer.mergeRequest.HeadSHA = firstSHA
		reviewer.comparison = domain.HeadComparison{Relation: relation}
		if relation == domain.HeadBehind {
			reviewer.comparison.Behind = 3
		}
		if relation == domain.HeadAhead {
			reviewer.comparison.Unpushed = []string{secondSHA}
		}
		chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
		chatModel = pressAndRun(t, chatModel, command("review"))
		assertContains(t, plainView(chatModel), "⚠ "+warning, "⚠ new drafts are blocked")
		chatModel = pressAndRun(t, chatModel, letter('2'))
		view := plainView(chatModel)
		assertContains(t, lineWith(t, view, "#12 Add x"), "⚠ "+warning)
		assertFits(t, chatModel, 160)
		if relation == domain.HeadAhead {
			assertContains(t, view, "2222222 ↑ change x")
			if strings.Contains(lineWith(t, view, "add y"), "↑") {
				t.Error("a pushed commit is marked unpushed")
			}
		}
		chatModel = pressAndRun(t, chatModel, enterKey, letter('m'))
		if chatModel.reviewPage.selection.composing || chatModel.notice != "no MR drafts: "+warning {
			t.Errorf("%s: notice %q", warning, chatModel.notice)
		}
	}

	chatModel := reviewModel(t, &fakeChat{}, threadReviewer(), Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey, letter(']'), letter('l'), letter('m'))
	if chatModel.reviewPage.selection.composing || !strings.Contains(chatModel.notice, "MR drafts only on All changes") {
		t.Errorf("on a commit: notice %q", chatModel.notice)
	}
	if strings.Contains(plainView(chatModel), "⚠") {
		t.Error("a warning with HEAD at the MR head")
	}

	chatModel = reviewModel(t, &fakeChat{}, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey)
	if strings.Contains(statusLine(t, chatModel), "m MR draft") {
		t.Error("m offered without a merge request")
	}
	for _, key := range []rune{'m', 'S'} {
		chatModel = pressAndRun(t, chatModel, letter(key))
		if chatModel.notice != "no MR features: no forge remote" || chatModel.reviewPage.submit != nil {
			t.Errorf("%c without a merge request: notice %q", key, chatModel.notice)
		}
	}
}

func TestReviewKeepsTheEditorWhenTheForgeRefusesADraft(t *testing.T) {
	reviewer := threadReviewer()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey, letter('j'), letter('m'))
	chatModel = typeText(t, chatModel, "keep me")
	reviewer.draftErr = &domain.ForgeHostError{Host: "git.x.y", Err: domain.ErrForgeAuth}
	chatModel = pressAndRun(t, chatModel, enterKey)
	if chatModel.notice != "save draft: token for git.x.y rejected" || !chatModel.reviewPage.selection.composing || chatModel.commentInput.Value() != "keep me" {
		t.Fatalf("after a refused draft: notice %q, editor %q", chatModel.notice, chatModel.commentInput.Value())
	}
	reviewer.draftErr = nil
	chatModel = pressAndRun(t, chatModel, enterKey)
	if len(reviewer.drafts) != 1 || chatModel.reviewPage.selection.active() {
		t.Errorf("retry: drafts %+v", reviewer.drafts)
	}
}

func TestReviewShowsTheDraftsOnTheForge(t *testing.T) {
	reviewer := threadReviewer()
	reviewer.drafts = []domain.ReviewDraft{{ID: "w1", Comment: domain.DraftComment{Path: "x.go", Line: 3, Body: "from the web"}}}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	assertContains(t, plainView(chatModel), "· 1 draft")
	assertOverviewRow(t, plainView(chatModel), "✎ from the web", "x.go:L3")

	reviewer.drafts = append(reviewer.drafts, domain.ReviewDraft{ID: "w2", Comment: domain.DraftComment{Path: "x.go", Side: domain.SideOld, Line: 2, Body: "also from the web"}})
	chatModel = pressAndRun(t, chatModel, letter('r'))
	assertContains(t, plainView(chatModel), "· 2 drafts")
	assertOverviewRow(t, plainView(chatModel), "✎ also from the web", "x.go:old L2")
	if reviewer.draftsRead != 2 {
		t.Errorf("drafts read %d times, want on open and on r", reviewer.draftsRead)
	}
}

func TestReviewSubmitsTheDrafts(t *testing.T) {
	reviewer := threadReviewer()
	reviewer.drafts = []domain.ReviewDraft{{ID: "d1", Comment: domain.DraftComment{Path: "x.go", Line: 3, Body: "one"}}}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	assertContains(t, plainView(chatModel), "· 1 draft")
	assertOverviewRow(t, plainView(chatModel), "✎ one", "x.go:L3")

	chatModel = pressAndRun(t, chatModel, letter('S'))
	view := plainView(chatModel)
	assertContains(t, view, "Submit review · #12 Add x", "1 comment to publish")
	assertContains(t, statusLine(t, chatModel), "tab verdict", "enter submit")
	assertFits(t, chatModel, 160)

	reviewer.submitErr = errors.New("forgejo refused: reject your own pull is not allowed")
	chatModel = pressAndRun(t, chatModel, tabKey, tabKey)
	chatModel = typeText(t, chatModel, "please fix")
	chatModel = pressAndRun(t, chatModel, enterKey)
	assertContains(t, plainView(chatModel), "submit failed: forgejo refused: reject your own pull is not allowed. The drafts are kept.")
	if chatModel.reviewPage.submit == nil || len(reviewer.drafts) != 1 {
		t.Fatalf("after a failed submit: notice %q, drafts %+v", chatModel.notice, reviewer.drafts)
	}

	reviewer.submitErr = nil
	chatModel = pressAndRun(t, chatModel, enterKey)
	want := []domain.ForgeReview{{Verdict: domain.VerdictRequestChanges, Body: "please fix"}}
	if !slices.Equal(reviewer.submitted, want) {
		t.Fatalf("submitted %+v", reviewer.submitted)
	}
	if chatModel.reviewPage.submit != nil || chatModel.notice != "review submitted with 1 comment" || reviewer.threadsRead != 2 || reviewer.draftsRead != 2 || reviewer.generalRead != 2 {
		t.Errorf("after submitting: notice %q, threads read %d, drafts read %d, general comments read %d",
			chatModel.notice, reviewer.threadsRead, reviewer.draftsRead, reviewer.generalRead)
	}
	if page := chatModel.reviewPage; len(page.drafts) != 0 || strings.Contains(plainView(chatModel), "✎ draft") {
		t.Errorf("drafts shown %+v", page.drafts)
	}

	chatModel = pressAndRun(t, chatModel, letter('S'), enterKey)
	if len(reviewer.submitted) != 1 || !strings.Contains(chatModel.notice, "nothing to submit") {
		t.Errorf("an empty comment review: notice %q", chatModel.notice)
	}
	chatModel = pressAndRun(t, chatModel, letter('2'), enterKey)
	if len(reviewer.submitted) != 2 || reviewer.submitted[1].Verdict != domain.VerdictApprove {
		t.Errorf("an approval without drafts: %+v", reviewer.submitted)
	}
}

func TestReviewAdoptsTheAgentsAnswerAsDraft(t *testing.T) {
	chat := &fakeChat{}
	reviewer := threadReviewer()
	chatModel := reviewModel(t, chat, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey, letter('j'), letter('c'))
	chatModel = typeText(t, chatModel, "why?")
	chatModel = pressAndRun(t, chatModel, enterKey)
	assertContains(t, statusLine(t, chatModel), "A answer to draft")
	chatModel = pressAndRun(t, chatModel, letter('A'))
	if chatModel.notice != "no answer from the agent yet" {
		t.Errorf("A before the answer: notice %q", chatModel.notice)
	}

	comment := chat.reviews[0][0]
	comment.ID = "c1-1"
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "Let me look."}},
		domain.EntryAdded{Entry: domain.AgentReply{Text: "Because **x** needs it."}})
	chatModel = pressAndRun(t, chatModel, letter('['), letter('A'))
	if chatModel.commentInput.Value() != "Because **x** needs it." || chatModel.reviewPage.commit != "" {
		t.Fatalf("editor holds %q on range %q", chatModel.commentInput.Value(), chatModel.reviewPage.commit)
	}
	assertContains(t, plainView(chatModel), "MR draft on x.go:2")
	chatModel = pressAndRun(t, chatModel, escKey, enterKey)
	want := domain.DraftComment{Path: "x.go", Side: domain.SideNew, Line: 2, Body: "Because **x** needs it."}
	if len(reviewer.drafts) != 1 || reviewer.drafts[0].Comment != want {
		t.Fatalf("drafts %+v", reviewer.drafts)
	}

	chatModel = pressAndRun(t, chatModel, letter(']'), letter(']'), letter('l'), letter('c'))
	chatModel = typeText(t, chatModel, "and here?")
	chatModel = pressAndRun(t, chatModel, enterKey, letter('A'))
	if chatModel.notice != "the comment was on a commit: MR drafts only on All changes" {
		t.Errorf("A on a commit's comment: notice %q", chatModel.notice)
	}
}

func TestReviewKeepsStaleDraftsBack(t *testing.T) {
	reviewer := threadReviewer()
	reviewer.drafts = []domain.ReviewDraft{
		{ID: "d1", HeadSHA: secondSHA, Comment: domain.DraftComment{Path: "x.go", Line: 3, Body: "current"}},
		{ID: "d2", HeadSHA: firstSHA, Comment: domain.DraftComment{Path: "x.go", Line: 1, Body: "older"}},
	}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	view := plainView(chatModel)
	assertOverviewRow(t, view, "✎ stale older", "x.go:L1")
	assertOverviewRow(t, view, "✎ current", "x.go:L3")

	chatModel = pressAndRun(t, chatModel, letter('S'))
	assertContains(t, plainView(chatModel), "1 comment to publish · 1 stale kept: re-anchor with E+enter")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if chatModel.notice != "review submitted with 1 comment · 1 stale draft kept: re-anchor with E+enter" {
		t.Errorf("notice %q", chatModel.notice)
	}
	if len(reviewer.drafts) != 1 || reviewer.drafts[0].ID != "d2" {
		t.Fatalf("drafts after submitting: %+v", reviewer.drafts)
	}
	page := chatModel.reviewPage
	stale := reviewer.drafts[0]
	for name, lines := range map[string][]string{
		"inline":          page.renderDraft(stale, 80),
		"overview detail": page.buildOverviewDetail(overviewItem{draft: &stale}, 80),
	} {
		if text := ansi.Strip(strings.Join(lines, "\n")); !strings.Contains(text, "✎ draft") || !strings.Contains(text, "stale") {
			t.Errorf("%s lacks the stale badge:\n%s", name, text)
		}
	}

	chatModel = pressAndRun(t, chatModel, letter('S'), enterKey)
	if len(reviewer.submitted) != 1 || !strings.Contains(chatModel.notice, "nothing to submit") {
		t.Errorf("a comment review of stale drafts alone: notice %q", chatModel.notice)
	}
}
