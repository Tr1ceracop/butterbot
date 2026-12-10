package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type fakeReviewer struct {
	opened  []string
	openErr error
	// mergeRequest is the branch's; without one MergeRequest fails with mergeRequestErr.
	mergeRequest    *domain.MergeRequest
	mergeRequestErr error
	threads         []domain.Thread
	threadsRead     int
	general         []domain.GeneralComment
	generalRead     int
	comparison      domain.HeadComparison
	// drafts outlive the reviews opened, as the forge's do.
	drafts     []domain.ReviewDraft
	draftIDs   int
	draftsRead int
	// draftErr fails the writes of drafts.
	draftErr  error
	submitted []domain.ForgeReview
	submitErr error
	// resolved records the SetResolved calls as "id true|false".
	resolved   []string
	resolveErr error
	// candidates, when set, are the merge requests found for HEAD with none
	// chosen; chosen records the indexes ChooseMergeRequest was given.
	candidates []domain.MergeRequestCandidate
	chosen     []int
	detached   bool
	// allChanges, when set, replaces the reviews' All changes diff.
	allChanges *domain.RenderedDiff
	// repoPath, when set, is the reviewed repo's worktree.
	repoPath string
}

func (reviewer *fakeReviewer) Repos(context.Context) ([]domain.WorkspaceRepo, error) { return nil, nil }

func (reviewer *fakeReviewer) Open(_ context.Context, repo string, _ port.ReviewOptions) (port.BranchReview, error) {
	reviewer.opened = append(reviewer.opened, repo)
	if reviewer.openErr != nil {
		return nil, reviewer.openErr
	}
	review := newFakeBranchReview(repo)
	review.reviewer = reviewer
	if reviewer.detached {
		review.history.Repo.Branch = ""
	}
	if reviewer.allChanges != nil {
		review.diffs[""] = *reviewer.allChanges
	}
	if reviewer.repoPath != "" {
		review.history.Repo.Path = reviewer.repoPath
	}
	return review, nil
}

const (
	firstSHA  = "1111111aaaaaaa"
	secondSHA = "2222222bbbbbbb"
)

// requestedRanges records the ranges every fake review rendered, "all" for all changes.
var requestedRanges []string

type fakeBranchReview struct {
	history  domain.BranchHistory
	diffs    map[string]domain.RenderedDiff
	reviewer *fakeReviewer
	// chosen is the candidate ChooseMergeRequest returned the review with.
	chosen *domain.MergeRequestCandidate
}

func (review *fakeBranchReview) MergeRequestCandidates() []domain.MergeRequestCandidate {
	if review.reviewer == nil {
		return nil
	}
	return slices.Clone(review.reviewer.candidates)
}

func (review *fakeBranchReview) ChooseMergeRequest(_ context.Context, index int) (port.BranchReview, error) {
	reviewer := review.reviewer
	if index < 0 || index >= len(reviewer.candidates) {
		return nil, fmt.Errorf("no candidate %d", index)
	}
	reviewer.chosen = append(reviewer.chosen, index)
	chosen := newFakeBranchReview(review.history.Repo.Name)
	chosen.history = review.history
	chosen.reviewer, chosen.chosen = reviewer, &reviewer.candidates[index]
	return chosen, nil
}

func (review *fakeBranchReview) MergeRequest() (domain.MergeRequest, error) {
	if review.chosen != nil {
		return review.chosen.MergeRequest, nil
	}
	if review.reviewer != nil && len(review.reviewer.candidates) > 1 {
		return domain.MergeRequest{}, domain.ErrMergeRequestNotChosen
	}
	if review.reviewer == nil || review.reviewer.mergeRequest == nil {
		if review.reviewer != nil && review.reviewer.mergeRequestErr != nil {
			return domain.MergeRequest{}, review.reviewer.mergeRequestErr
		}
		return domain.MergeRequest{}, domain.ErrUnknownForge
	}
	return *review.reviewer.mergeRequest, nil
}

func (review *fakeBranchReview) Threads(context.Context) ([]domain.Thread, error) {
	if _, err := review.MergeRequest(); err != nil {
		return nil, err
	}
	review.reviewer.threadsRead++
	return slices.Clone(review.reviewer.threads), nil
}

func (review *fakeBranchReview) GeneralComments(context.Context) ([]domain.GeneralComment, error) {
	if _, err := review.MergeRequest(); err != nil {
		return nil, err
	}
	review.reviewer.generalRead++
	return slices.Clone(review.reviewer.general), nil
}

func (review *fakeBranchReview) HeadComparison() domain.HeadComparison {
	if review.chosen != nil {
		return review.chosen.Comparison
	}
	if _, err := review.MergeRequest(); err != nil {
		return domain.HeadComparison{}
	}
	return review.reviewer.comparison
}

func (review *fakeBranchReview) Drafts(context.Context) ([]domain.ReviewDraft, error) {
	if _, err := review.MergeRequest(); err != nil {
		return nil, err
	}
	review.reviewer.draftsRead++
	return slices.Clone(review.reviewer.drafts), nil
}

func (review *fakeBranchReview) SaveDraft(_ context.Context, draft domain.ReviewDraft) error {
	mergeRequest, err := review.MergeRequest()
	if err != nil {
		return err
	}
	reviewer := review.reviewer
	if reviewer.draftErr != nil {
		return reviewer.draftErr
	}
	if draft.ID == "" {
		if draft.Comment.ReplyTo == "" && review.history.Head != mergeRequest.HeadSHA {
			return domain.ErrHeadMismatch
		}
		reviewer.draftIDs++
		draft.ID = fmt.Sprintf("d%d", reviewer.draftIDs)
		reviewer.drafts = append(reviewer.drafts, draft)
		return nil
	}
	for index := range reviewer.drafts {
		if reviewer.drafts[index].ID == draft.ID {
			reviewer.drafts[index].Comment.Body = draft.Comment.Body
			if reviewer.drafts[index].HeadSHA != "" {
				reviewer.drafts[index].HeadSHA = mergeRequest.HeadSHA
			}
			return nil
		}
	}
	return domain.ErrNoSuchDraft
}

func (review *fakeBranchReview) SetResolved(_ context.Context, threadID string, resolved bool) error {
	if _, err := review.MergeRequest(); err != nil {
		return err
	}
	reviewer := review.reviewer
	if reviewer.resolveErr != nil {
		return reviewer.resolveErr
	}
	reviewer.resolved = append(reviewer.resolved, fmt.Sprintf("%s %t", threadID, resolved))
	for index := range reviewer.threads {
		if reviewer.threads[index].ID == threadID {
			reviewer.threads[index].Resolved = resolved
		}
	}
	for index := range reviewer.general {
		if reviewer.general[index].ID == threadID {
			reviewer.general[index].Resolved = resolved
		}
	}
	return nil
}

func (review *fakeBranchReview) DeleteDraft(_ context.Context, id string) error {
	reviewer := review.reviewer
	if reviewer.draftErr != nil {
		return reviewer.draftErr
	}
	reviewer.drafts = slices.DeleteFunc(reviewer.drafts, func(draft domain.ReviewDraft) bool { return draft.ID == id })
	return nil
}

func (review *fakeBranchReview) Submit(_ context.Context, verdict domain.ReviewVerdict, body string) (int, error) {
	mergeRequest, err := review.MergeRequest()
	if err != nil {
		return 0, err
	}
	reviewer := review.reviewer
	if reviewer.submitErr != nil {
		return 0, reviewer.submitErr
	}
	reviewer.submitted = append(reviewer.submitted, domain.ForgeReview{Verdict: verdict, Body: body})
	stale := slices.DeleteFunc(slices.Clone(reviewer.drafts), func(draft domain.ReviewDraft) bool { return !draft.Stale(mergeRequest.HeadSHA) })
	count := len(reviewer.drafts) - len(stale)
	reviewer.drafts = stale
	return count, nil
}

func newFakeBranchReview(repo string) *fakeBranchReview {
	return &fakeBranchReview{
		history: domain.BranchHistory{
			Repo:   domain.WorkspaceRepo{Name: repo, Path: "/work/" + repo, Branch: "feat/x"},
			Target: "origin/main", Base: "0000000ccccccc", Head: secondSHA,
			Commits: []domain.Commit{{SHA: firstSHA, Parent: "0000000ccccccc", Subject: "add y"}, {SHA: secondSHA, Parent: firstSHA, Subject: "change x"}},
		},
		diffs: map[string]domain.RenderedDiff{
			"":        renderedOf(secondSHA, xGo, yGo),
			firstSHA:  renderedOf(firstSHA, yGo),
			secondSHA: renderedOf(secondSHA, xGo),
		},
	}
}

func (review *fakeBranchReview) History() domain.BranchHistory { return review.history }
func (review *fakeBranchReview) Range(commit string) (domain.DiffRange, error) {
	history := review.history
	if commit == "" {
		return domain.DiffRange{Repo: history.Repo.Name, From: history.Base, To: history.Head}, nil
	}
	found, known := history.Commit(commit)
	if !known {
		return domain.DiffRange{}, domain.ErrNoSuchCommit
	}
	return domain.DiffRange{Repo: history.Repo.Name, From: found.Parent, To: found.SHA}, nil
}
func (review *fakeBranchReview) Diff(context.Context, string) ([]domain.FileDiff, error) {
	return nil, nil
}
func (review *fakeBranchReview) RenderDiff(_ context.Context, commit string) (domain.RenderedDiff, error) {
	requestedRanges = append(requestedRanges, cmp(commit, "all"))
	return review.diffs[commit], nil
}

func cmp(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func reviewModel(t *testing.T, chat *fakeChat, reviewer *fakeReviewer, options Options) model {
	t.Helper()
	requestedRanges = nil
	options.Name, options.RootDir, options.Review = "work", "/work", reviewer
	chatModel := newModel(context.Background(), chat, options)
	chatModel.liveInterval = 0
	chatModel = runCmd(t, chatModel, chatModel.Init())
	updated, cmd := chatModel.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	return runCmd(t, updated.(model), cmd)
}

func TestReviewPageShowsTheBranch(t *testing.T) {
	reviewer := &fakeReviewer{}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	if !slices.Equal(reviewer.opened, []string{"api"}) {
		t.Fatalf("opened %v: one repo opens at once", reviewer.opened)
	}
	view := plainView(chatModel)
	assertContains(t, view, "api · feat/x → origin/main · base 0000000 · head 2222222 · 2 commits", "all changes",
		"▸ All changes", "1111111 add y", "2222222 change x", "Files (2)", "  M x.go", "  A y.go",
		"x.go · 1 of 2 · +3 −1", "@@ -1,3 +1,4 @@", "-old", "+new")
	if strings.Contains(view, "Message the agent") {
		t.Error("the chat shows under the review page")
	}
	assertContains(t, lineWith(t, view, "enter lines"), "[/] commit", "s side by side", "esc back")
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('k'), letter('k'))
	if len(requestedRanges) != 1 {
		t.Errorf("rendered %v: moving past a range loads it", requestedRanges)
	}
	assertContains(t, plainView(chatModel), "enter show")
	chatModel = pressAndRun(t, chatModel, enterKey)
	view = plainView(chatModel)
	assertContains(t, view, "commit 1 of 2 · 1111111", "▸ 1111111 add y", "Files (1)", "+hello")
	if strings.Contains(view, "x.go") {
		t.Errorf("the first commit shows another commit's file:\n%s", view)
	}
	chatModel = pressAndRun(t, chatModel, letter(']'))
	assertContains(t, plainView(chatModel), "commit 2 of 2 · 2222222", "-old")
	chatModel = pressAndRun(t, chatModel, letter('['), letter('['), letter('['))
	assertContains(t, plainView(chatModel), "▸ All changes")
	if want := []string{"all", firstSHA, secondSHA}; !slices.Equal(requestedRanges, want) {
		t.Errorf("rendered %v, want %v: each range once", requestedRanges, want)
	}

	chatModel = pressAndRun(t, chatModel, letter('j'))
	assertContains(t, plainView(chatModel), "y.go · 2 of 2", "+hello")

	narrow := resized(chatModel, 90, 30)
	assertFits(t, narrow, 90)

	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.reviewPage.open || !strings.Contains(plainView(chatModel), "Message the agent") {
		t.Errorf("esc did not go back to the chat:\n%s", plainView(chatModel))
	}
}

func TestReviewSideBySideKeepsLineSelection(t *testing.T) {
	chatModel := reviewModel(t, &fakeChat{}, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey)
	page := chatModel.reviewPage
	rows, _ := page.shownRows()
	if !page.diffFocused || rows[page.cursor].Plain != "-old" {
		t.Fatalf("cursor not on the first change: %+v", page)
	}
	chatModel = pressAndRun(t, chatModel, letter('v'), letter('j'), letter('j'))
	if got := lineTexts(chatModel.reviewPage.selectedLines()); !slices.Equal(got, []string{"old", "new", "more"}) {
		t.Errorf("unified selection %v", got)
	}
	assertContains(t, plainView(chatModel), "3 lines selected")
	chatModel = pressAndRun(t, chatModel, escKey, letter('k'), letter('k'), letter('s'))

	view := plainView(chatModel)
	assertContains(t, view, "side by side", "h/l column", "s unified")
	paired := lineWith(t, view, "-old")
	if !strings.Contains(paired, "+new") || strings.Index(paired, "-old") > strings.Index(paired, "+new") {
		t.Errorf("removed and added lines not paired: %q", paired)
	}
	if line := lineWith(t, view, "+more"); strings.Contains(line, "-") {
		t.Errorf("an added line without a removed one has a left cell: %q", line)
	}
	if line := lineWith(t, view, "package x"); strings.Count(line, "package x") != 2 {
		t.Errorf("a context line is not in both columns: %q", line)
	}
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('l'), letter('v'), letter('j'))
	if got := lineTexts(chatModel.reviewPage.selectedLines()); !slices.Equal(got, []string{"new", "more"}) {
		t.Errorf("selection in the right column %v", got)
	}
	chatModel = pressAndRun(t, chatModel, escKey, letter('k'), letter('h'), letter('v'), letter('j'))
	if got := lineTexts(chatModel.reviewPage.selectedLines()); !slices.Equal(got, []string{"old", "new", "more"}) {
		t.Errorf("selection from the left column %v", got)
	}
	chatModel = pressAndRun(t, chatModel, escKey, letter('s'))
	page = chatModel.reviewPage
	rows, _ = page.shownRows()
	if page.sideBySide || rows[page.cursor].Plain != "+more" {
		t.Errorf("the cursor moved switching layouts: %q", rows[page.cursor].Plain)
	}
}

func lineTexts(lines []domain.DiffLine) []string {
	var texts []string
	for _, line := range lines {
		texts = append(texts, line.Text)
	}
	return texts
}

func TestReviewListsTheReposOfAWorkspace(t *testing.T) {
	chat := &fakeChat{repos: []domain.WorkspaceRepo{{Name: "api", Branch: "main"}, {Name: "web", Branch: "feat/web"}}}
	reviewer := &fakeReviewer{}
	chatModel := reviewModel(t, chat, reviewer, Options{})
	if got := chatModel.completions("review "); !slices.Equal(got, []string{"review api", "review web"}) {
		t.Errorf("completions %v", got)
	}
	chatModel = pressAndRun(t, chatModel, command("review"))
	assertContains(t, plainView(chatModel), "Review: choose a repo", "api  main", "web  feat/web", "enter review")
	chatModel = pressAndRun(t, chatModel, letter('j'), enterKey)
	if !slices.Equal(reviewer.opened, []string{"web"}) {
		t.Errorf("opened %v", reviewer.opened)
	}
	assertContains(t, plainView(chatModel), "web · feat/x → origin/main")

	chatModel = pressAndRun(t, chatModel, escKey, command("review docs"))
	if chatModel.reviewPage.open || !strings.Contains(chatModel.notice, "no repo docs") {
		t.Errorf("unknown repo: open %v, notice %q", chatModel.reviewPage.open, chatModel.notice)
	}
	chatModel = pressAndRun(t, chatModel, command("review api"))
	if !slices.Equal(reviewer.opened, []string{"web", "api"}) {
		t.Errorf("opened %v", reviewer.opened)
	}
}

func TestReviewStartsOnThePage(t *testing.T) {
	reviewer := &fakeReviewer{}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{OpenReview: true, ReviewRepo: "api"})
	if !slices.Equal(reviewer.opened, []string{"api"}) || !chatModel.reviewPage.open {
		t.Fatalf("opened %v", reviewer.opened)
	}
	assertContains(t, plainView(chatModel), "api · feat/x → origin/main", "-old")

	failing := &fakeReviewer{openErr: fmt.Errorf("api: %w", domain.ErrNoCommits)}
	chatModel = reviewModel(t, &fakeChat{}, failing, Options{OpenReview: true})
	assertContains(t, plainView(chatModel), "Review of api", "The branch has no commits yet.")
	assertContains(t, statusLine(t, chatModel), "r retry", "esc back")
	failing.openErr = nil
	chatModel = pressAndRun(t, chatModel, letter('r'))
	if !slices.Equal(failing.opened, []string{"api", "api"}) || chatModel.reviewPage.openErr != nil || chatModel.reviewPage.review == nil {
		t.Fatalf("r after a failed open: opened %v, err %v", failing.opened, chatModel.reviewPage.openErr)
	}
	assertContains(t, plainView(chatModel), "api · feat/x → origin/main")
	chatModel = pressAndRun(t, chatModel, letter('q'))
	if chatModel.reviewPage.open {
		t.Error("q did not leave the page")
	}
}

func TestReviewWithoutAReviewer(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	if chatModel.reviewPage.open || chatModel.notice == "" {
		t.Errorf("open %v, notice %q", chatModel.reviewPage.open, chatModel.notice)
	}
}

func TestSplitRowsPairRemovedWithAddedLines(t *testing.T) {
	file := domain.FileDiff{Repo: "api", NewPath: "a.go", OldPath: "a.go", Hunks: []domain.Hunk{{Lines: []domain.DiffLine{
		contextLine(1, 1, "a"), removedLine(2, "b"), removedLine(3, "c"), addedLine(2, "B"),
		addedLine(3, "C"), addedLine(4, "D"), removedLine(4, "e"), {Kind: domain.LineAdded, NewNo: 5, Text: "E", NoNewlineAtEnd: true},
	}}}}
	rows := fileRows(renderedOf("s", file), 0)
	rows = append(rows, domain.DiffRow{Kind: domain.RowNoNewline, File: 0, Hunk: 0, Line: 7, Plain: `\ No newline at end of file`})
	split := splitRows(rows, file)
	// rows: 0 hunk header, 1 a, 2 -b, 3 -c, 4 +B, 5 +C, 6 +D, 7 -e, 8 +E, 9 \
	want := []splitRow{
		{left: -1, right: -1, full: 0},
		{left: 1, right: 1, full: -1},
		{left: 2, right: 4, full: -1},
		{left: 3, right: 5, full: -1},
		{left: -1, right: 6, full: -1},
		{left: 7, right: 8, full: -1},
		{left: -1, right: 9, full: -1},
	}
	if !slices.Equal(split, want) {
		t.Errorf("split\n got %+v\nwant %+v", split, want)
	}
	if split[4].cell(false) != 6 || split[2].cell(true) != 4 || split[0].cell(true) != 0 {
		t.Error("the cursor does not fall back to the other column")
	}
	if splitPosition(split, 8) != 5 {
		t.Errorf("position of +E: %d", splitPosition(split, 8))
	}
}

func TestReviewCommentGoesToTheAgent(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey, letter('v'), letter('j'), letter('c'))
	assertContains(t, plainView(chatModel), "comment on api/x.go:2", "INSERT", "esc normal")
	assertFits(t, chatModel, 160)
	chatModel = typeText(t, chatModel, "why?")
	if chatModel.input.Value() != "" {
		t.Error("the comment went to the chat input")
	}
	assertContains(t, lineWith(t, plainView(chatModel), "NORMAL"), "enter send")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if len(chat.reviews) != 1 || len(chat.reviews[0]) != 1 {
		t.Fatalf("reviews %+v", chat.reviews)
	}
	comment := chat.reviews[0][0]
	wantCommits := domain.CommitRange{From: "0000000ccccccc", To: secondSHA}
	if comment.Commits != wantCommits || comment.Turn != 0 || comment.Snapshot != "" || comment.Body != "why?" ||
		!slices.Equal(lineTexts(comment.Excerpt), []string{"old", "new"}) {
		t.Errorf("comment %+v", comment)
	}
	page := chatModel.reviewPage
	if page.selection.active() || chatModel.notice != "comment sent" {
		t.Errorf("selection %+v, notice %q", page.selection, chatModel.notice)
	}
	assertInOrder(t, plainView(chatModel), "+new", "you · queued", "new comment", "why?")
	comment.ID = "c1"
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.UserComments{Comments: []domain.ReviewComment{comment}}},
		domain.TurnStarted{Index: 1})
	assertInOrder(t, plainView(chatModel), "+new", "you · c1", "why?", "waiting for the agent")
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.ThreadReplied{ThreadID: "c1", Body: "Because of the API."}})
	view := plainView(chatModel)
	assertInOrder(t, view, "+new", "you · c1", "why?", "agent", "Because of the API.")
	if strings.Contains(view, "── agent") || strings.Contains(view, "queued") {
		t.Errorf("drawer or queued comment shown:\n%s", view)
	}
	assertFits(t, chatModel, 160)

	assertContains(t, plainView(chatModel), "R reply")
	chatModel = pressAndRun(t, chatModel, letter('R'))
	assertContains(t, plainView(chatModel), "reply to c1")
	chatModel = typeText(t, chatModel, "which API?")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if want := []string{"c1: which API?"}; !slices.Equal(chat.threadReplies, want) {
		t.Errorf("replies %q, want %q", chat.threadReplies, want)
	}
	assertInOrder(t, plainView(chatModel), "Because of the API.", "you · queued", "which API?")

	chatModel = pressAndRun(t, chatModel, letter(']'), letter(']'))
	assertContains(t, plainView(chatModel), "commit 2 of 2", "▐-old", "▐+new")
	if line := lineWith(t, plainView(chatModel), "+more"); strings.ContainsAny(line, "●▐") {
		t.Errorf("marker on an uncommented line: %q", line)
	}
	chatModel = pressAndRun(t, chatModel, letter('s'))
	assertContains(t, lineWith(t, plainView(chatModel), "+new"), "▐")

	chatModel = pressAndRun(t, chatModel, letter('l'), letter('l'), letter('c'), letter('x'), escKey, enterKey)
	if len(chat.reviews) != 2 {
		t.Fatalf("reviews %+v", chat.reviews)
	}
	onCommit := chat.reviews[1][0]
	if want := (domain.CommitRange{From: firstSHA, To: secondSHA, Single: true}); onCommit.Commits != want ||
		!slices.Equal(lineTexts(onCommit.Excerpt), []string{"new"}) {
		t.Errorf("comment on a commit %+v", onCommit)
	}
}

func TestReviewCommentEditorCancels(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), enterKey, letter('s'), letter('c'))
	assertContains(t, plainView(chatModel), "comment on api/x.go:-2")
	chatModel = pressAndRun(t, chatModel, escKey, escKey)
	page := chatModel.reviewPage
	if page.selection.composing || !page.selection.selecting || chatModel.inserting {
		t.Errorf("esc in the editor: %+v", page.selection)
	}
	chatModel = pressAndRun(t, chatModel, escKey, escKey, escKey)
	if chatModel.reviewPage.open || len(chat.reviews) != 0 {
		t.Errorf("esc did not lead back to the chat, reviews %+v", chat.reviews)
	}
}

func TestReviewPageAnswersPermissions(t *testing.T) {
	chat := &fakeChat{}
	chatModel := reviewModel(t, chat, &fakeReviewer{}, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	chatModel = apply(chatModel, domain.PermissionAsked{Request: domain.PermissionRequested{RequestID: "p", Tool: "Bash", Description: "run the tests"}})
	view := plainView(chatModel)
	assertContains(t, view, "Allow Bash?", "permission waiting: y/n", "y allow")
	chatModel = pressAndRun(t, chatModel, letter('y'))
	if decision, answered := chat.answers["p"]; !answered || !decision.Allow || len(chatModel.permissions) != 0 {
		t.Errorf("answers %+v", chat.answers)
	}
	if !chatModel.reviewPage.open {
		t.Error("answering left the review page")
	}
}

func threadReviewer() *fakeReviewer {
	return &fakeReviewer{
		mergeRequest: &domain.MergeRequest{
			Forge: "forgejo", Number: 12, Title: "Add x", Author: "alice", State: "open", HeadSHA: secondSHA,
			SourceBranch: "feat/x", TargetBranch: "main", Description: "Why **x** matters.",
		},
		threads: []domain.Thread{
			{ID: "t1", Path: "x.go", Side: domain.SideNew, Line: 2, Commit: secondSHA, Comments: []domain.ThreadComment{
				{Author: "bob", Body: "looks odd"}, {Author: "carol", Body: "agreed"},
			}},
			{ID: "t2", Path: "x.go", Side: domain.SideOld, Line: 2, Commit: secondSHA, Resolved: true, Comments: []domain.ThreadComment{
				{Author: "dave", Body: "fine now"}, {Author: "bob", Body: "ok"},
			}},
			{ID: "t3", Path: "y.go", Side: domain.SideNew, Line: 9, Commit: firstSHA, Outdated: true, Comments: []domain.ThreadComment{
				{Author: "erin", Body: "was wrong"},
			}},
		},
	}
}

func TestReviewShowsTheMergeRequestAndItsThreads(t *testing.T) {
	reviewer := threadReviewer()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	if chatModel.reviewPage.tab != reviewOverviewTab {
		t.Fatal("a review with a merge request opens on the Overview")
	}
	chatModel = pressAndRun(t, chatModel, letter('2'))
	view := plainView(chatModel)
	assertContains(t, view, "api · feat/x → origin/main", "#12 Add x · @alice · open · feat/x → main · 3 threads (1 outdated)")
	for _, removed := range []string{"Outdated threads", "y.go:9 erin", "d description", "Drafts ("} {
		if strings.Contains(view, removed) {
			t.Errorf("the Changes tab shows %q", removed)
		}
	}
	assertContains(t, lineWith(t, view, "  M x.go"), "◆2")
	if line := lineWith(t, view, "  A y.go"); strings.Contains(line, "◆") {
		t.Errorf("an outdated thread is counted: %q", line)
	}
	afterNew := view[strings.Index(view, "+new"):]
	assertInOrder(t, afterNew, "╭─ bob", "│ looks odd", "╰─", "  ╭─ carol", "│ agreed", "╰─")
	assertContains(t, view, "✓ resolved · dave: fine now (+1)")
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, enterKey, letter('j'), letter('j'))
	rows, _ := chatModel.reviewPage.shownRows()
	if got := rows[chatModel.reviewPage.cursor].Plain; got != "+more" {
		t.Errorf("j stepped onto %q: thread lines are not rows", got)
	}
	chatModel = pressAndRun(t, chatModel, letter('k'), letter('k'), letter('v'), letter('j'), letter('j'))
	if got := lineTexts(chatModel.reviewPage.selectedLines()); !slices.Equal(got, []string{"old", "new", "more"}) {
		t.Errorf("selection across threads %v", got)
	}
	chatModel = pressAndRun(t, chatModel, escKey, letter('s'))
	view = plainView(chatModel)
	assertContains(t, view, "looks odd", "✓ resolved · dave")
	if line := lineWith(t, view, "looks odd"); strings.Index(line, "looks odd") < 60 {
		t.Errorf("a new-side thread is not under the right column: %q", line)
	}
	assertFits(t, chatModel, 160)

	chatModel = pressAndRun(t, chatModel, letter('s'), escKey, letter(']'))
	view = plainView(chatModel)
	if strings.Contains(view, "looks odd") || strings.Contains(view, "◆") {
		t.Errorf("the first commit shows threads of the head:\n%s", view)
	}
	chatModel = pressAndRun(t, chatModel, letter(']'))
	view = plainView(chatModel)
	assertContains(t, view, "commit 2 of 2", "looks odd")
	if strings.Contains(view, "resolved") {
		t.Errorf("an old-side thread shows on a commit:\n%s", view)
	}

	chatModel = pressAndRun(t, chatModel, letter('r'))
	if reviewer.threadsRead != 2 || !strings.Contains(plainView(chatModel), "3 threads") {
		t.Errorf("r read the threads %d times in all", reviewer.threadsRead)
	}
	if chatModel.reviewPage.tab != reviewChangesTab {
		t.Error("r left the Changes tab")
	}
}

func TestReviewSaysWhyItHasNoMergeRequest(t *testing.T) {
	cases := map[string]error{
		"no MR features: git.x.y not in forges.json (:forges)": &domain.ForgeHostError{Host: "git.x.y", Err: domain.ErrUnknownForge},
		"no MR features: no token for git.x.y (:forges)":       &domain.ForgeHostError{Host: "git.x.y", Err: domain.ErrNoForgeToken},
		"no MR features: token for git.x.y rejected (:forges)": &domain.ForgeHostError{Host: "git.x.y", Err: domain.ErrForgeAuth},
		"no open MR":                      &domain.ForgeHostError{Host: "git.x.y", Err: domain.ErrNoMergeRequest},
		"no MR features: no forge remote": domain.ErrUnknownForge,
	}
	for want, mergeRequestErr := range cases {
		reviewer := &fakeReviewer{mergeRequestErr: mergeRequestErr}
		chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
		chatModel = pressAndRun(t, chatModel, command("review"))
		view := plainView(chatModel)
		assertContains(t, view, want)
		if strings.Contains(view, "S submit") || reviewer.threadsRead != 0 {
			t.Errorf("%s: MR keys shown or threads read", want)
		}
		if chatModel.reviewPage.tab != reviewChangesTab {
			t.Errorf("%s: without a merge request the page opens on Overview", want)
		}
	}
}
