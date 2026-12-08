package forgejo

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
)

func TestPostReviewSendsCommentsInOneReview(t *testing.T) {
	comments := []domain.DraftComment{
		{Path: "a.go", Side: domain.SideNew, StartLine: 2, Line: 4, Body: "range"},
		{Path: "b.go", Side: domain.SideOld, Line: 3, Body: "removed"},
	}
	wantComments := []forgejoapi.CreatePullReviewComment{
		{Path: "a.go", Body: "range", NewPosition: 4},
		{Path: "b.go", Body: "removed", OldPosition: 3},
	}
	cases := []struct {
		name     string
		review   domain.ForgeReview
		comments []domain.DraftComment
		want     forgejoapi.CreatePullReviewOptions
	}{
		{"comment with summary", domain.ForgeReview{Verdict: domain.VerdictComment, Body: "summary"}, comments,
			forgejoapi.CreatePullReviewOptions{Event: "COMMENT", Body: "summary", CommitID: "head", Comments: wantComments}},
		{"comment without summary", domain.ForgeReview{Verdict: domain.VerdictComment}, comments,
			forgejoapi.CreatePullReviewOptions{Event: "COMMENT", Body: "2 comments on the diff.", CommitID: "head", Comments: wantComments}},
		{"changes without summary", domain.ForgeReview{Verdict: domain.VerdictRequestChanges}, comments[:1],
			forgejoapi.CreatePullReviewOptions{Event: "REQUEST_CHANGES", Body: "1 comment on the diff.", CommitID: "head", Comments: wantComments[:1]}},
		{"approve", domain.ForgeReview{Verdict: domain.VerdictApprove}, comments,
			forgejoapi.CreatePullReviewOptions{Event: "APPROVED", CommitID: "head", Comments: wantComments}},
		{"summary alone", domain.ForgeReview{Verdict: domain.VerdictRequestChanges, Body: "fix"}, nil,
			forgejoapi.CreatePullReviewOptions{Event: "REQUEST_CHANGES", Body: "fix", CommitID: "head"}},
	}
	for _, testCase := range cases {
		fake := newFakeForgejo(t)
		if err := New(fake.config("secret")).PostReview(context.Background(), mergeRequestOn(fake), testCase.review, testCase.comments); err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		gotJSON, _ := json.Marshal(fake.posted)
		wantJSON, _ := json.Marshal([]forgejoapi.CreatePullReviewOptions{testCase.want})
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s: posted %s\nwant %s", testCase.name, gotJSON, wantJSON)
		}
	}
}

func TestPostReviewOnOwnPullRequestSaysWhyItIsRefused(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.refusal = "approve your own pull is not allowed"
	err := New(fake.config("secret")).PostReview(context.Background(), mergeRequestOn(fake), domain.ForgeReview{Verdict: domain.VerdictApprove}, nil)
	if err == nil || err.Error() != "forgejo refused: approve your own pull is not allowed" {
		t.Errorf("PostReview() = %v", err)
	}
}

func TestPostReviewWithoutTokenFails(t *testing.T) {
	fake := newFakeForgejo(t)
	err := New(fake.config("")).PostReview(context.Background(), mergeRequestOn(fake), domain.ForgeReview{Body: "b"}, nil)
	if !errors.Is(err, domain.ErrNoForgeToken) || fake.requests.Load() != 0 {
		t.Fatalf("err = %v after %d requests", err, fake.requests.Load())
	}
}

func TestPostReviewRefusesACommentWithoutLine(t *testing.T) {
	fake := newFakeForgejo(t)
	err := New(fake.config("secret")).PostReview(context.Background(), mergeRequestOn(fake), domain.ForgeReview{Body: "b"}, []domain.DraftComment{{Path: "a.go"}})
	if err == nil || fake.requests.Load() != 0 {
		t.Errorf("PostReview() = %v after %d requests", err, fake.requests.Load())
	}
}
