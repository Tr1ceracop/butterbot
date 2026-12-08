package review

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// fakePublisher is a forge keeping one user's pending review.
type fakePublisher struct {
	drafts    []domain.ReviewDraft
	nextID    int
	submitted []domain.ForgeReview
	err       error
}

func (publisher *fakePublisher) Drafts(context.Context, domain.MergeRequest) ([]domain.ReviewDraft, error) {
	return slices.Clone(publisher.drafts), nil
}

func (publisher *fakePublisher) CreateDraft(_ context.Context, _ domain.MergeRequest, comment domain.DraftComment) (domain.ReviewDraft, error) {
	publisher.nextID++
	draft := domain.ReviewDraft{ID: strconv.Itoa(publisher.nextID), Comment: comment}
	publisher.drafts = append(publisher.drafts, draft)
	return draft, nil
}

func (publisher *fakePublisher) UpdateDraft(_ context.Context, _ domain.MergeRequest, id, body string) error {
	for index := range publisher.drafts {
		if publisher.drafts[index].ID == id {
			publisher.drafts[index].Comment.Body = body
			return nil
		}
	}
	return domain.ErrNoSuchDraft
}

func (publisher *fakePublisher) DeleteDraft(_ context.Context, _ domain.MergeRequest, id string) error {
	kept := slices.DeleteFunc(slices.Clone(publisher.drafts), func(draft domain.ReviewDraft) bool { return draft.ID == id })
	if len(kept) == len(publisher.drafts) {
		return domain.ErrNoSuchDraft
	}
	publisher.drafts = kept
	return nil
}

func (publisher *fakePublisher) Submit(_ context.Context, _ domain.MergeRequest, review domain.ForgeReview) error {
	if publisher.err != nil {
		return publisher.err
	}
	publisher.submitted = append(publisher.submitted, review)
	publisher.drafts = nil
	return nil
}

func openWithDrafts(t *testing.T, headSHA string, publisher *fakePublisher) port.BranchReview {
	t.Helper()
	mergeRequests := &fakeMergeRequests{found: []domain.MergeRequest{{Forge: "forgejo", Project: "o/r", Number: 7, HeadSHA: headSHA}}}
	service := New(Dependencies{
		Workspace: fakeWorkspace{}, History: &fakeHistory{}, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{},
		MergeRequests: mergeRequests, Publisher: publisher,
	})
	review, err := service.Open(context.Background(), "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return review
}

func TestDraftsLiveOnTheForgeUntilSubmitted(t *testing.T) {
	ctx := context.Background()
	publisher := &fakePublisher{}
	review := openWithDrafts(t, "c2", publisher)
	if comparison := review.HeadComparison(); comparison.Relation != domain.HeadPushed {
		t.Errorf("comparison %+v", comparison)
	}

	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.go", Line: 3, Body: "one"}}); err != nil {
		t.Fatal(err)
	}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "b.go", Side: domain.SideOld, Line: 1, Body: "two"}}); err != nil {
		t.Fatal(err)
	}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{ID: "1", Comment: domain.DraftComment{Body: "one, edited"}}); err != nil {
		t.Fatal(err)
	}
	drafts, err := review.Drafts(ctx)
	want := []domain.ReviewDraft{
		{ID: "1", Comment: domain.DraftComment{Path: "a.go", Line: 3, Body: "one, edited"}},
		{ID: "2", Comment: domain.DraftComment{Path: "b.go", Side: domain.SideOld, Line: 1, Body: "two"}},
	}
	if err != nil || !reflect.DeepEqual(drafts, want) {
		t.Fatalf("Drafts() = %+v, %v", drafts, err)
	}
	if err := review.DeleteDraft(ctx, "missing"); !errors.Is(err, domain.ErrNoSuchDraft) {
		t.Errorf("DeleteDraft(missing) = %v", err)
	}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.go", Body: "no line"}}); !errors.Is(err, domain.ErrInvalidSelection) {
		t.Errorf("SaveDraft() without a line = %v", err)
	}

	publisher.err = domain.ErrForgeAuth
	if _, err := review.Submit(ctx, domain.VerdictApprove, "lgtm"); !errors.Is(err, domain.ErrForgeAuth) {
		t.Errorf("Submit() = %v", err)
	}
	publisher.err = nil
	count, err := review.Submit(ctx, domain.VerdictRequestChanges, "fix it")
	if err != nil || count != 2 {
		t.Fatalf("Submit() = %d, %v", count, err)
	}
	wantSubmitted := []domain.ForgeReview{{Verdict: domain.VerdictRequestChanges, Body: "fix it"}}
	if !reflect.DeepEqual(publisher.submitted, wantSubmitted) {
		t.Errorf("submitted %+v", publisher.submitted)
	}
	if _, err := review.Submit(ctx, domain.VerdictComment, "  "); !errors.Is(err, domain.ErrEmptyReview) || len(publisher.submitted) != 1 {
		t.Errorf("empty comment review: %v", err)
	}
	if count, err := review.Submit(ctx, domain.VerdictApprove, ""); err != nil || count != 0 {
		t.Errorf("an approval needs no body: %d, %v", count, err)
	}
}

func TestNewDraftsNeedTheMergeRequestsHead(t *testing.T) {
	ctx := context.Background()
	publisher := &fakePublisher{drafts: []domain.ReviewDraft{{ID: "9", Comment: domain.DraftComment{Path: "a.go", Line: 1, Body: "from the web"}}}}
	review := openWithDrafts(t, "pushed-earlier", publisher)
	if comparison := review.HeadComparison(); comparison.Relation != domain.HeadAhead {
		t.Errorf("comparison %+v", comparison)
	}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.go", Line: 3}}); !errors.Is(err, domain.ErrHeadMismatch) {
		t.Errorf("SaveDraft() = %v", err)
	}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{ID: "9", Comment: domain.DraftComment{Body: "edited"}}); err != nil || publisher.drafts[0].Comment.Body != "edited" {
		t.Errorf("editing a draft's text needs no head: %v", err)
	}

	withoutMergeRequest, err := New(Dependencies{Workspace: fakeWorkspace{}, History: &fakeHistory{}, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}, Publisher: publisher}).
		Open(ctx, "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutMergeRequest.Drafts(ctx); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("Drafts() without a merge request: %v", err)
	}
	if comparison := withoutMergeRequest.HeadComparison(); comparison.Relation != domain.HeadUnknown {
		t.Errorf("comparison without a merge request %+v", comparison)
	}
}

func TestSubmitCountsOnlyTheDraftsOnTheMergeRequestsHead(t *testing.T) {
	ctx := context.Background()
	publisher := &fakePublisher{drafts: []domain.ReviewDraft{
		{ID: "1", HeadSHA: "c2", Comment: domain.DraftComment{Path: "a.go", Line: 1, Body: "current"}},
		{ID: "2", HeadSHA: "c1", Comment: domain.DraftComment{Path: "a.go", Line: 2, Body: "stale"}},
	}}
	review := openWithDrafts(t, "c2", publisher)
	if count, err := review.Submit(ctx, domain.VerdictComment, ""); err != nil || count != 1 {
		t.Errorf("Submit() = %d, %v; want the current draft alone", count, err)
	}

	publisher.drafts = []domain.ReviewDraft{{ID: "2", HeadSHA: "c1", Comment: domain.DraftComment{Path: "a.go", Line: 2, Body: "stale"}}}
	if _, err := review.Submit(ctx, domain.VerdictComment, ""); !errors.Is(err, domain.ErrEmptyReview) {
		t.Errorf("comment review of stale drafts alone: %v", err)
	}
}

func TestSubmitCountsDraftsOnTheMergeRequestAsAWhole(t *testing.T) {
	publisher := &fakePublisher{drafts: []domain.ReviewDraft{
		{ID: "1", Comment: domain.DraftComment{Path: "a.go", Line: 1, Body: "on a line"}},
		{ID: "2", Comment: domain.DraftComment{Body: "general, made in the web UI"}},
	}}
	review := openWithDrafts(t, "c2", publisher)
	if count, err := review.Submit(context.Background(), domain.VerdictComment, ""); err != nil || count != 2 {
		t.Errorf("Submit() = %d, %v; want both drafts the forge publishes", count, err)
	}
}

type fakeResolver struct {
	calls []string
}

func (resolver *fakeResolver) SetResolved(_ context.Context, mergeRequest domain.MergeRequest, threadID string, resolved bool) error {
	resolver.calls = append(resolver.calls, mergeRequest.Project+" "+threadID+" "+strconv.FormatBool(resolved))
	return nil
}

func TestRepliesNeedNoHead(t *testing.T) {
	ctx := context.Background()
	publisher := &fakePublisher{}
	review := openWithDrafts(t, "pushed-earlier", publisher)
	thread := domain.Thread{ID: "t1", Path: "a.go", Line: 4}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: thread.Reply("why?")}); err != nil {
		t.Fatalf("SaveDraft(reply) = %v", err)
	}
	general := domain.GeneralComment{ID: "g1"}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: general.Reply("thanks")}); err != nil {
		t.Fatalf("SaveDraft(reply to a general comment) = %v", err)
	}
	want := []domain.DraftComment{
		{ReplyTo: "t1", Path: "a.go", Line: 4, Body: "why?"},
		{ReplyTo: "g1", Body: "thanks"},
	}
	if len(publisher.drafts) != 2 || publisher.drafts[0].Comment != want[0] || publisher.drafts[1].Comment != want[1] {
		t.Errorf("drafts %+v", publisher.drafts)
	}
}

func TestSetResolvedGoesToTheMergeRequestsForge(t *testing.T) {
	ctx := context.Background()
	resolver := &fakeResolver{}
	mergeRequests := &fakeMergeRequests{found: []domain.MergeRequest{{Forge: "gitlab", Project: "o/r", Number: 7, HeadSHA: "c2"}}}
	service := New(Dependencies{
		Workspace: fakeWorkspace{}, History: &fakeHistory{}, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{},
		MergeRequests: mergeRequests, Resolver: resolver,
	})
	review, err := service.Open(ctx, "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := review.SetResolved(ctx, "d1", true); err != nil || !reflect.DeepEqual(resolver.calls, []string{"o/r d1 true"}) {
		t.Errorf("SetResolved() = %v, calls %v", err, resolver.calls)
	}

	withoutMergeRequest, err := New(Dependencies{Workspace: fakeWorkspace{}, History: &fakeHistory{}, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}, Resolver: resolver}).
		Open(ctx, "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := withoutMergeRequest.SetResolved(ctx, "d1", false); !errors.Is(err, domain.ErrUnknownForge) || len(resolver.calls) != 1 {
		t.Errorf("SetResolved() without a merge request = %v", err)
	}
}
