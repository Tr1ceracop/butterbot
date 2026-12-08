package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func resolvableReviewer() *fakeReviewer {
	reviewer := overviewReviewer()
	for index := range reviewer.threads {
		reviewer.threads[index].Resolvable = true
	}
	reviewer.general[0].Replyable, reviewer.general[0].Resolvable = true, true
	reviewer.draftIDs = len(reviewer.drafts)
	return reviewer
}

func TestReviewRepliesInChanges(t *testing.T) {
	reviewer := resolvableReviewer()
	reviewer.drafts = nil
	// A reply is anchored by its thread: the checkout need not be the MR's head.
	reviewer.mergeRequest.HeadSHA = firstSHA
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey)
	assertContains(t, statusLine(t, chatModel), "R reply", "z unresolve", "e open file")

	chatModel = pressAndRun(t, chatModel, letter('R'))
	assertContains(t, plainView(chatModel), "MR draft reply to the thread on x.go:-2", "INSERT")
	chatModel = pressAndRun(t, typeText(t, chatModel, "why"), enterKey)
	if len(reviewer.drafts) != 1 || reviewer.drafts[0].Comment != reviewer.threads[1].Reply("why") {
		t.Fatalf("drafts %+v, notice %q", reviewer.drafts, chatModel.notice)
	}
	view := plainView(chatModel)
	assertInOrder(t, view, "-old", "✓ resolved · dave", "╭─ ✎ draft reply", "│ why", "+new", "╭─ bob")
	if strings.Contains(view, "╭─ ✎ draft ─") {
		t.Error("the reply also shows as a draft of its own")
	}
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('R'))
	chatModel = pressAndRun(t, typeText(t, chatModel, "agreed too"), enterKey)
	if len(reviewer.drafts) != 2 || reviewer.drafts[1].Comment.ReplyTo != "t1" {
		t.Fatalf("drafts %+v", reviewer.drafts)
	}
	assertInOrder(t, plainView(chatModel), "+new", "╭─ bob", "  ╭─ carol", "╭─ ✎ draft reply", "│ agreed too", "+more")
	assertContains(t, statusLine(t, chatModel), "E edit draft", "X delete draft", "z resolve")

	chatModel = pressAndRun(t, chatModel, letter('E'))
	if chatModel.commentInput.Value() != "agreed too" {
		t.Fatalf("editor holds %q", chatModel.commentInput.Value())
	}
	assertContains(t, plainView(chatModel), "edit MR draft reply to the thread on x.go:2")
	chatModel = pressAndRun(t, typeText(t, chatModel, "!"), enterKey)
	if reviewer.drafts[1].Comment.Body != "agreed too!" {
		t.Errorf("after editing %+v", reviewer.drafts)
	}
	chatModel = pressAndRun(t, chatModel, letter('X'))
	if len(reviewer.drafts) != 1 || chatModel.notice != "draft reply to the thread on x.go:2 deleted" {
		t.Errorf("X left %+v, notice %q", reviewer.drafts, chatModel.notice)
	}

	reads := reviewer.threadsRead
	chatModel = pressAndRun(t, chatModel, letter('z'))
	if fmt.Sprint(reviewer.resolved) != "[t1 true]" || reviewer.threadsRead != reads+1 || chatModel.notice != "thread resolved" {
		t.Errorf("z resolved %v, threads read %d, notice %q", reviewer.resolved, reviewer.threadsRead-reads, chatModel.notice)
	}
	assertContains(t, plainView(chatModel), "✓ resolved · bob: looks odd (+1)")
	chatModel = pressAndRun(t, chatModel, letter('z'))
	if fmt.Sprint(reviewer.resolved) != "[t1 true t1 false]" || chatModel.notice != "thread unresolved" {
		t.Errorf("z again %v, notice %q", reviewer.resolved, chatModel.notice)
	}

	reviewer.resolveErr = errors.New("forgejo: this instance's API cannot resolve threads")
	chatModel = pressAndRun(t, chatModel, letter('z'))
	if chatModel.notice != "resolve: forgejo: this instance's API cannot resolve threads" || chatModel.reviewPage.forgeBusy != "" {
		t.Errorf("a failing resolve: notice %q", chatModel.notice)
	}

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('R'))
	if chatModel.notice != "no thread on this line" || chatModel.reviewPage.selection.composing {
		t.Errorf("R without a thread: notice %q", chatModel.notice)
	}
	chatModel = pressAndRun(t, chatModel, letter('z'))
	if chatModel.notice != "no thread on this line" {
		t.Errorf("z without a thread: notice %q", chatModel.notice)
	}
}

func TestReviewPicksTheFirstOpenThreadOfALine(t *testing.T) {
	reviewer := resolvableReviewer()
	reviewer.threads = append([]domain.Thread{{ID: "t0", Path: "x.go", Side: domain.SideNew, Line: 2, Commit: secondSHA, Resolved: true, Resolvable: true,
		Comments: []domain.ThreadComment{{Author: "zoe", Body: "done"}}}}, reviewer.threads...)
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey, letter('j'), letter('z'))
	if fmt.Sprint(reviewer.resolved) != "[t1 true]" {
		t.Errorf("z resolved %v, want the open thread", reviewer.resolved)
	}
	chatModel = pressAndRun(t, chatModel, letter('z'))
	if fmt.Sprint(reviewer.resolved) != "[t1 true t0 false]" {
		t.Errorf("z resolved %v, want the first once all are resolved", reviewer.resolved)
	}

	reviewer.threads[0].Resolvable, reviewer.threads[1].Resolvable = false, false
	chatModel = pressAndRun(t, chatModel, letter('r'), letter('2'), enterKey, letter('j'), letter('z'))
	if chatModel.notice != "the forge does not resolve this thread" {
		t.Errorf("z on a thread the forge does not resolve: notice %q", chatModel.notice)
	}
}

func TestReviewRepliesInTheOverview(t *testing.T) {
	reviewer := resolvableReviewer()
	chatModel := overviewModel(t, reviewer, 160, 50)
	entries := len(chatModel.reviewPage.overviewItems())
	chatModel = selectEntry(t, chatModel, threadPosition)
	assertContains(t, statusLine(t, chatModel), "R reply", "z resolve", "e open file")

	chatModel = pressAndRun(t, chatModel, letter('R'))
	assertInOrder(t, plainView(chatModel), "agreed", "MR draft reply to the thread on x.go:2", "INSERT")
	chatModel = pressAndRun(t, typeText(t, chatModel, "will do"), enterKey)
	reply := reviewer.drafts[len(reviewer.drafts)-1]
	if reply.Comment != reviewer.threads[0].Reply("will do") || chatModel.reviewPage.selection.active() {
		t.Fatalf("drafts %+v, notice %q", reviewer.drafts, chatModel.notice)
	}
	if got := len(chatModel.reviewPage.overviewItems()); got != entries {
		t.Errorf("%d entries, want %d: a reply is no entry of its own", got, entries)
	}
	view := plainView(chatModel)
	assertOverviewRow(t, view, "bob looks odd (+1) ✎+1", "x.go:L2")
	assertInOrder(t, view, "╭─ bob", "  ╭─ carol", "agreed", "╭─ ✎ draft reply", "│ will do")
	assertContains(t, statusLine(t, chatModel), "E edit draft", "X delete draft")
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('E'))
	if chatModel.commentInput.Value() != "will do" {
		t.Fatalf("editor holds %q", chatModel.commentInput.Value())
	}
	chatModel = pressAndRun(t, typeText(t, chatModel, " now"), enterKey)
	if reviewer.drafts[len(reviewer.drafts)-1].Comment.Body != "will do now" {
		t.Errorf("after editing %+v", reviewer.drafts)
	}
	chatModel = pressAndRun(t, chatModel, letter('X'))
	if slices.ContainsFunc(reviewer.drafts, func(draft domain.ReviewDraft) bool { return draft.Comment.ReplyTo != "" }) {
		t.Errorf("X left %+v", reviewer.drafts)
	}

	chatModel = pressAndRun(t, selectEntry(t, chatModel, approvedPosition), letter('R'))
	chatModel = pressAndRun(t, typeText(t, chatModel, "thanks"), enterKey)
	if reply := reviewer.drafts[len(reviewer.drafts)-1].Comment; reply != reviewer.general[0].Reply("thanks") {
		t.Errorf("reply to a general comment %+v, notice %q", reply, chatModel.notice)
	}
	assertInOrder(t, plainView(chatModel), "ship it", "╭─ ✎ draft reply", "│ thanks")
	chatModel = pressAndRun(t, chatModel, letter('z'))
	if fmt.Sprint(reviewer.resolved) != "[g1 true]" {
		t.Errorf("z on a general comment resolved %v", reviewer.resolved)
	}

	for _, test := range []struct {
		position int
		key      rune
		notice   string
	}{
		{generalPosition, 'R', "the forge has no replies to comments not on a line"},
		{generalPosition, 'z', "the forge does not resolve this discussion"},
		{draftPosition, 'R', "R replies to a thread or a general comment"},
		{draftPosition, 'z', "z resolves a thread or a general comment"},
	} {
		chatModel = pressAndRun(t, selectEntry(t, chatModel, test.position), letter(test.key))
		if chatModel.notice != test.notice || chatModel.reviewPage.selection.active() {
			t.Errorf("%c on entry %d: notice %q", test.key, test.position, chatModel.notice)
		}
	}
}

func TestReviewRepliesToDiscussionsTheForgeNoLongerLists(t *testing.T) {
	reviewer := overviewReviewer()
	reviewer.drafts = append(reviewer.drafts,
		domain.ReviewDraft{ID: "d3", Comment: domain.DraftComment{ReplyTo: "gone-general", Body: "orphaned reply"}},
		domain.ReviewDraft{ID: "d4", Comment: domain.DraftComment{ReplyTo: "gone-thread", Path: "x.go", Side: domain.SideNew, Line: 3, Body: "reply on a line"}},
	)
	chatModel := overviewModel(t, reviewer, 160, 50)
	view := plainView(chatModel)
	assertOverviewRow(t, view, "✎ orphaned reply", "reply")
	assertOverviewRow(t, view, "✎ reply on a line", "x.go:L3")
	chatModel = pressAndRun(t, chatModel, letter('G'))
	assertInOrder(t, plainView(chatModel), "reply to a general comment the forge no longer lists", "✎ draft reply", "orphaned reply")
	chatModel = pressAndRun(t, chatModel, letter('X'))
	if slices.ContainsFunc(reviewer.drafts, func(draft domain.ReviewDraft) bool { return draft.ID == "d3" }) {
		t.Errorf("X left %+v", reviewer.drafts)
	}
}

func TestReviewEditOpensTheFileInTheEditor(t *testing.T) {
	reviewer := overviewReviewer()
	reviewer.repoPath = t.TempDir()
	xPath := filepath.Join(reviewer.repoPath, "x.go")
	if err := os.WriteFile(xPath, []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	editor := &fakeEditor{reply: "package x\n"}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel.editor = editor.edit
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'))

	expect := func(what string, line int) {
		t.Helper()
		if editor.path != xPath || editor.line != line {
			t.Errorf("%s: editor opened %q at %d, want %q at %d", what, editor.path, editor.line, xPath, line)
		}
		editor.path, editor.line = "", -1
	}
	chatModel = pressAndRun(t, chatModel, letter('e'))
	expect("Changes with the files in focus", 0)
	chatModel = pressAndRun(t, chatModel, enterKey, letter('e'))
	expect("a removed line", 2)
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'), letter('e'))
	expect("an added line", 3)

	chatModel = pressAndRun(t, chatModel, letter('1'))
	for _, test := range []struct {
		position int
		line     int
	}{
		{threadPosition, 2},
		{outdatedPosition, 2},
		{draftPosition, 3},
		{oldDraftPosition, 1},
	} {
		chatModel = pressAndRun(t, selectEntry(t, chatModel, test.position), letter('e'))
		expect(fmt.Sprintf("entry %d", test.position), test.line)
	}
	for _, test := range []struct {
		position int
		notice   string
	}{
		{0, "e opens the file of a comment on a line"},
		{generalPosition, "e opens the file of a comment on a line"},
		{gonePosition, "gone.go no longer exists"},
	} {
		chatModel = pressAndRun(t, selectEntry(t, chatModel, test.position), letter('e'))
		if editor.path != "" || chatModel.notice != test.notice {
			t.Errorf("entry %d: editor opened %q, notice %q", test.position, editor.path, chatModel.notice)
		}
	}
}

func TestReviewRefusesRepliesTheForgeTakesNone(t *testing.T) {
	reviewer := resolvableReviewer()
	for index := range reviewer.threads {
		reviewer.threads[index].NoReplies = reviewer.threads[index].Outdated
	}
	chatModel := selectEntry(t, overviewModel(t, reviewer, 160, 50), outdatedPosition)
	if strings.Contains(statusLine(t, chatModel), "R reply") {
		t.Errorf("status offers R on a thread the forge takes no reply to: %q", statusLine(t, chatModel))
	}
	chatModel = pressAndRun(t, chatModel, letter('R'))
	if chatModel.notice != domain.ErrOutdatedReply.Error() || chatModel.reviewPage.selection.active() {
		t.Errorf("R on an outdated thread: notice %q", chatModel.notice)
	}

	reviewer = resolvableReviewer()
	reviewer.drafts = nil
	reviewer.threads[1].NoReplies = true
	chatModel = reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('2'), enterKey)
	if status := statusLine(t, chatModel); strings.Contains(status, "R reply") || !strings.Contains(status, "z unresolve") {
		t.Errorf("status in Changes: %q", status)
	}
	chatModel = pressAndRun(t, chatModel, letter('R'))
	if chatModel.notice != "the forge takes no reply to this thread from butterbot" || chatModel.reviewPage.selection.active() || len(reviewer.drafts) != 0 {
		t.Errorf("R in Changes: notice %q, drafts %+v", chatModel.notice, reviewer.drafts)
	}
}

func TestReviewShowsGeneralDraftsAndStaleReplies(t *testing.T) {
	reviewer := resolvableReviewer()
	reviewer.drafts = append(reviewer.drafts,
		domain.ReviewDraft{ID: "d5", HeadSHA: firstSHA, Comment: reviewer.threads[0].Reply("from an older head")},
		domain.ReviewDraft{ID: "d6", Comment: domain.DraftComment{Body: "made in the web UI"}},
	)
	chatModel := overviewModel(t, reviewer, 160, 50)
	assertOverviewRow(t, plainView(chatModel), "✎ made in the web UI", "general")

	chatModel = pressAndRun(t, chatModel, letter('G'))
	assertInOrder(t, plainView(chatModel), "general comment draft, published with the review", "✎ draft", "made in the web UI")
	assertContains(t, statusLine(t, chatModel), "E edit draft", "X delete draft")
	chatModel = pressAndRun(t, chatModel, letter('X'))
	if slices.ContainsFunc(reviewer.drafts, func(draft domain.ReviewDraft) bool { return draft.ID == "d6" }) || chatModel.notice != "general draft deleted" {
		t.Errorf("X left %+v, notice %q", reviewer.drafts, chatModel.notice)
	}

	chatModel = selectEntry(t, chatModel, threadPosition)
	assertInOrder(t, plainView(chatModel), "╭─ ✎ draft reply", "stale", "from an older head")
}
