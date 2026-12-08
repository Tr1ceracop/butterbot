package forges

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// memoryDrafts is a ReviewDraftStore of one merge request.
type memoryDrafts struct {
	drafts []domain.ReviewDraft
	nextID int
}

func (store *memoryDrafts) Drafts(context.Context, domain.MergeRequest) ([]domain.ReviewDraft, error) {
	return append([]domain.ReviewDraft{}, store.drafts...), nil
}

func (store *memoryDrafts) AddDraft(_ context.Context, _ domain.MergeRequest, draft domain.ReviewDraft) (domain.ReviewDraft, error) {
	store.nextID++
	draft.ID = strconv.Itoa(store.nextID)
	store.drafts = append(store.drafts, draft)
	return draft, nil
}

func (store *memoryDrafts) ReplaceDraft(_ context.Context, _ domain.MergeRequest, draft domain.ReviewDraft) error {
	for index := range store.drafts {
		if store.drafts[index].ID == draft.ID {
			store.drafts[index] = draft
			return nil
		}
	}
	return fmt.Errorf("%s: %w", draft.ID, domain.ErrNoSuchDraft)
}

func (store *memoryDrafts) DeleteDrafts(_ context.Context, _ domain.MergeRequest, ids []string) error {
	for _, id := range ids {
		if !slices.ContainsFunc(store.drafts, func(draft domain.ReviewDraft) bool { return draft.ID == id }) {
			return fmt.Errorf("%s: %w", id, domain.ErrNoSuchDraft)
		}
	}
	store.drafts = slices.DeleteFunc(store.drafts, func(draft domain.ReviewDraft) bool { return slices.Contains(ids, draft.ID) })
	return nil
}

type fakePoster struct {
	threads  []domain.Thread
	reviews  []domain.ForgeReview
	comments [][]domain.DraftComment
	err      error
}

func (poster *fakePoster) Threads(context.Context, domain.MergeRequest) ([]domain.Thread, error) {
	return poster.threads, nil
}

func (poster *fakePoster) PostReview(_ context.Context, _ domain.MergeRequest, review domain.ForgeReview, comments []domain.DraftComment) error {
	if poster.err != nil {
		return poster.err
	}
	poster.reviews = append(poster.reviews, review)
	poster.comments = append(poster.comments, comments)
	return nil
}

func TestLocalDraftsAreAnchoredOnTheHeadTheyWereWrittenOn(t *testing.T) {
	ctx := context.Background()
	store := &memoryDrafts{}
	publisher := localDrafts{store: store, poster: &fakePoster{}}
	written := domain.MergeRequest{Forge: "forgejo", HeadSHA: "old"}
	draft, err := publisher.CreateDraft(ctx, written, domain.DraftComment{Path: "a.go", Line: 2, Body: "why?"})
	if err != nil || draft.HeadSHA != "old" {
		t.Fatalf("CreateDraft() = %+v, %v", draft, err)
	}
	moved := domain.MergeRequest{Forge: "forgejo", HeadSHA: "new"}
	drafts, _ := publisher.Drafts(ctx, moved)
	if len(drafts) != 1 || !drafts[0].Stale(moved.HeadSHA) {
		t.Fatalf("Drafts() after the head moved = %+v, want one stale", drafts)
	}
	if err := publisher.UpdateDraft(ctx, moved, draft.ID, "still why?"); err != nil {
		t.Fatal(err)
	}
	want := domain.ReviewDraft{ID: draft.ID, HeadSHA: "new", Comment: domain.DraftComment{Path: "a.go", Line: 2, Body: "still why?"}}
	if drafts, _ := publisher.Drafts(ctx, moved); !reflect.DeepEqual(drafts, []domain.ReviewDraft{want}) {
		t.Errorf("Drafts() after editing = %+v, want it re-anchored: %+v", drafts, want)
	}
	if err := publisher.UpdateDraft(ctx, moved, "9", "x"); !errors.Is(err, domain.ErrNoSuchDraft) {
		t.Errorf("UpdateDraft() of an unknown ID = %v", err)
	}
	if err := publisher.DeleteDraft(ctx, moved, draft.ID); err != nil || len(store.drafts) != 0 {
		t.Errorf("DeleteDraft() = %v, left %+v", err, store.drafts)
	}
}

func TestLocalDraftsSubmitPostsTheCurrentOnesAndKeepsStaleOnes(t *testing.T) {
	ctx := context.Background()
	mergeRequest := domain.MergeRequest{Forge: "forgejo", HeadSHA: "head"}
	current := domain.DraftComment{Path: "a.go", Line: 2, Body: "current"}
	stale := domain.ReviewDraft{ID: "2", HeadSHA: "old", Comment: domain.DraftComment{Path: "b.go", Line: 1, Body: "stale"}}
	store := &memoryDrafts{drafts: []domain.ReviewDraft{{ID: "1", HeadSHA: "head", Comment: current}, stale}, nextID: 2}
	poster := &fakePoster{err: errors.New("forgejo refused: approve your own pull is not allowed")}
	publisher := localDrafts{store: store, poster: poster}

	review := domain.ForgeReview{Verdict: domain.VerdictApprove, Body: "ok"}
	if err := publisher.Submit(ctx, mergeRequest, review); err == nil || !strings.Contains(err.Error(), "own pull") {
		t.Fatalf("Submit() = %v, want the refusal", err)
	}
	if len(store.drafts) != 2 {
		t.Fatalf("a failed submit removed drafts: %+v", store.drafts)
	}

	poster.err = nil
	if err := publisher.Submit(ctx, mergeRequest, review); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(poster.reviews, []domain.ForgeReview{review}) || !reflect.DeepEqual(poster.comments, [][]domain.DraftComment{{current}}) {
		t.Errorf("posted %+v with %+v, want %+v with only the current draft", poster.reviews, poster.comments, review)
	}
	if !reflect.DeepEqual(store.drafts, []domain.ReviewDraft{stale}) {
		t.Errorf("drafts after submit = %+v, want only the stale one", store.drafts)
	}

	if err := publisher.Submit(ctx, mergeRequest, domain.ForgeReview{Verdict: domain.VerdictComment, Body: "summary"}); err != nil {
		t.Fatal(err)
	}
	if len(poster.comments) != 2 || poster.comments[1] != nil || len(store.drafts) != 1 {
		t.Errorf("summary-only submit posted %+v, left %+v", poster.comments, store.drafts)
	}
}

func TestLocalDraftRepliesKeepTheirThreadsLineAndGoStaleWithTheHead(t *testing.T) {
	ctx := context.Background()
	store := &memoryDrafts{}
	thread := domain.Thread{ID: "31", Path: "a.go", Side: domain.SideNew, Line: 4}
	poster := &fakePoster{threads: []domain.Thread{thread}}
	publisher := localDrafts{store: store, poster: poster}
	written := domain.MergeRequest{Forge: "forgejo", HeadSHA: "old"}
	reply, err := publisher.CreateDraft(ctx, written, thread.Reply("agreed"))
	if err != nil || reply.HeadSHA != "old" {
		t.Fatalf("CreateDraft(reply) = %+v, %v; want it on the head it was written on", reply, err)
	}
	general := domain.GeneralComment{ID: "comment 5"}
	if _, err := publisher.CreateDraft(ctx, written, general.Reply("thanks")); !errors.Is(err, domain.ErrNoReplies) || len(store.drafts) != 1 {
		t.Errorf("CreateDraft(reply to a general comment) = %v", err)
	}

	moved := domain.MergeRequest{Forge: "forgejo", HeadSHA: "new"}
	if err := publisher.Submit(ctx, moved, domain.ForgeReview{Verdict: domain.VerdictComment, Body: "s"}); err != nil {
		t.Fatal(err)
	}
	if len(poster.comments) != 1 || poster.comments[0] != nil || len(store.drafts) != 1 {
		t.Fatalf("a reply from an older head was posted: %+v, left %+v", poster.comments, store.drafts)
	}
	if err := publisher.UpdateDraft(ctx, moved, reply.ID, "agreed!"); err != nil || store.drafts[0].HeadSHA != "new" {
		t.Fatalf("UpdateDraft(reply) = %v, %+v", err, store.drafts)
	}
	if err := publisher.Submit(ctx, moved, domain.ForgeReview{Verdict: domain.VerdictComment}); err != nil {
		t.Fatal(err)
	}
	want := thread.Reply("agreed!")
	if len(poster.comments) != 2 || !reflect.DeepEqual(poster.comments[1], []domain.DraftComment{want}) || len(store.drafts) != 0 {
		t.Errorf("posted %+v, left %+v", poster.comments, store.drafts)
	}
}

func TestLocalDraftsRefuseRepliesToOutdatedOrMissingThreads(t *testing.T) {
	ctx := context.Background()
	store := &memoryDrafts{}
	outdated := domain.Thread{ID: "31", Path: "a.go", Side: domain.SideNew, Line: 4, Outdated: true, NoReplies: true}
	current := domain.Thread{ID: "32", Path: "a.go", Side: domain.SideNew, Line: 9}
	poster := &fakePoster{threads: []domain.Thread{outdated, current}}
	publisher := localDrafts{store: store, poster: poster}
	written := domain.MergeRequest{Forge: "forgejo", HeadSHA: "old"}

	if _, err := publisher.CreateDraft(ctx, written, outdated.Reply("late")); !errors.Is(err, domain.ErrOutdatedReply) {
		t.Errorf("CreateDraft(reply to an outdated thread) = %v, want ErrOutdatedReply", err)
	}
	gone := domain.Thread{ID: "40", Path: "a.go", Side: domain.SideNew, Line: 2}
	if _, err := publisher.CreateDraft(ctx, written, gone.Reply("hello?")); !errors.Is(err, domain.ErrNoReplies) {
		t.Errorf("CreateDraft(reply to a thread gone) = %v, want ErrNoReplies", err)
	}
	if len(store.drafts) != 0 {
		t.Fatalf("refused replies were kept: %+v", store.drafts)
	}

	reply, err := publisher.CreateDraft(ctx, written, current.Reply("agreed"))
	if err != nil {
		t.Fatal(err)
	}
	poster.threads[1].Outdated, poster.threads[1].NoReplies = true, true
	moved := domain.MergeRequest{Forge: "forgejo", HeadSHA: "new"}
	if err := publisher.UpdateDraft(ctx, moved, reply.ID, "agreed!"); !errors.Is(err, domain.ErrOutdatedReply) || store.drafts[0].HeadSHA != "old" {
		t.Errorf("re-anchoring a reply whose thread went outdated = %v, %+v; want it refused and kept stale", err, store.drafts)
	}
}
