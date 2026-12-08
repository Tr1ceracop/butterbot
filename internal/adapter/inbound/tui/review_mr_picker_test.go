package tui

import (
	"reflect"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func candidateReviewer() *fakeReviewer {
	reviewer := threadReviewer()
	reviewer.detached = true
	atHead := *reviewer.mergeRequest
	ahead := domain.MergeRequest{
		Forge: "forgejo", Number: 15, Title: "Add more", Author: "bob", State: "open", HeadSHA: "3333333ddddddd",
		SourceBranch: "feat/more", TargetBranch: "release",
	}
	reviewer.candidates = []domain.MergeRequestCandidate{
		{MergeRequest: atHead, Comparison: domain.HeadComparison{Relation: domain.HeadPushed}},
		{MergeRequest: ahead, Comparison: domain.HeadComparison{Relation: domain.HeadBehind, Behind: 3}},
	}
	return reviewer
}

func TestReviewPicksAMergeRequestOfSeveral(t *testing.T) {
	reviewer := candidateReviewer()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	view := plainView(chatModel)
	assertContains(t, view, "api · detached at 2222222 → origin/main", "Review: choose a merge request",
		"Open MRs for detached at 2222222", "#12 Add x · feat/x → main · @alice · at HEAD",
		"#15 Add more · feat/more → release · @bob · 3 commits ahead", "enter use MR", "esc without MR")
	assertFits(t, chatModel, 160)
	if reviewer.threadsRead != 0 || chatModel.reviewPage.picker == nil {
		t.Fatalf("threads read %d before a choice", reviewer.threadsRead)
	}

	chatModel = pressAndRun(t, chatModel, letter('j'), enterKey)
	view = plainView(chatModel)
	if chatModel.reviewPage.picker != nil || !reflect.DeepEqual(reviewer.chosen, []int{1}) {
		t.Fatalf("enter chose %v, picker %+v", reviewer.chosen, chatModel.reviewPage.picker)
	}
	assertContains(t, view, "#15 Add more · @bob · open · feat/more → release", "⚠ MR is 3 commits ahead of your checkout (pushed: 3333333)", "M choose MR")
	if reviewer.threadsRead != 1 {
		t.Errorf("threads read %d times after the choice", reviewer.threadsRead)
	}
	chatModel = pressAndRun(t, chatModel, letter('j'), enterKey, letter('m'))
	if chatModel.reviewPage.selection.composing || !strings.HasPrefix(chatModel.notice, "no MR drafts: MR is 3 commits ahead") {
		t.Errorf("draft off the MR head: notice %q", chatModel.notice)
	}

	chatModel = pressAndRun(t, chatModel, escKey, letter('M'))
	if picker := chatModel.reviewPage.picker; picker == nil || picker.choice != 1 {
		t.Fatalf("M opened %+v, want the picker on the MR shown", picker)
	}
	assertContains(t, plainView(chatModel), "esc keep MR")
	chatModel = pressAndRun(t, chatModel, letter('k'), enterKey)
	assertContains(t, plainView(chatModel), "#12 Add x · @alice · open · feat/x → main")
	if !reflect.DeepEqual(reviewer.chosen, []int{1, 0}) {
		t.Errorf("chosen %v", reviewer.chosen)
	}

	chatModel = pressAndRun(t, chatModel, letter('r'))
	if !reflect.DeepEqual(reviewer.chosen, []int{1, 0, 0}) || chatModel.reviewPage.picker != nil {
		t.Errorf("r chose %v, picker %+v; want the MR shown chosen again", reviewer.chosen, chatModel.reviewPage.picker)
	}
	assertContains(t, plainView(chatModel), "#12 Add x · @alice")
}

func TestReviewWithoutChoosingAMergeRequest(t *testing.T) {
	reviewer := candidateReviewer()
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), escKey)
	if !chatModel.reviewPage.open || chatModel.reviewPage.picker != nil {
		t.Fatal("esc did not leave the picker for the page")
	}
	view := plainView(chatModel)
	assertContains(t, view, "2 open MRs for HEAD: M chooses one", "x.go", "M choose MR")
	if strings.Contains(view, "d description") || reviewer.threadsRead != 0 || len(reviewer.chosen) != 0 {
		t.Errorf("MR features without a choice: threads read %d, chosen %v", reviewer.threadsRead, reviewer.chosen)
	}
	chatModel = pressAndRun(t, chatModel, letter('r'))
	if chatModel.reviewPage.picker != nil {
		t.Error("r brought the picker back after esc")
	}
	chatModel = pressAndRun(t, chatModel, letter('M'))
	if chatModel.reviewPage.picker == nil {
		t.Error("M did not open the picker")
	}

	single := threadReviewer()
	chatModel = reviewModel(t, &fakeChat{}, single, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"), letter('M'))
	if chatModel.reviewPage.picker != nil || chatModel.notice != "no other open MR for HEAD" {
		t.Errorf("M with one MR: notice %q", chatModel.notice)
	}
}

func TestReviewOnADetachedHeadWithoutMergeRequest(t *testing.T) {
	reviewer := &fakeReviewer{mergeRequestErr: domain.ErrNoMergeRequest, detached: true}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{})
	chatModel = pressAndRun(t, chatModel, command("review"))
	assertContains(t, plainView(chatModel), "api · detached at 2222222 → origin/main", "no open MR at 2222222")
}
