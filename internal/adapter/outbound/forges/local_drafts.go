package forges

import (
	"context"
	"fmt"
	"slices"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// reviewPoster is the adapter of a forge that posts whole reviews.
type reviewPoster interface {
	ReviewPoster
	Threads(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.Thread, error)
}

// localDrafts is the ReviewPublisher for a forge whose drafts others could
// see: it keeps them in store until Submit posts them with the review.
// Such a forge anchors a reply on its thread's line in the current diff,
// so a reply too is kept with the head it was written on, and goes stale
// when the head moves: its thread may be outdated by then.
type localDrafts struct {
	store  port.ReviewDraftStore
	poster reviewPoster
}

var _ port.ReviewPublisher = localDrafts{}

func (publisher localDrafts) Drafts(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.ReviewDraft, error) {
	return publisher.store.Drafts(ctx, mergeRequest)
}

// CreateDraft keeps a reply on its thread's line, where Forgejo groups it
// into the thread once posted; a comment not on a line has no thread.
func (publisher localDrafts) CreateDraft(ctx context.Context, mergeRequest domain.MergeRequest, comment domain.DraftComment) (domain.ReviewDraft, error) {
	if comment.ReplyTo != "" {
		if comment.Line <= 0 {
			return domain.ReviewDraft{}, fmt.Errorf("%s: %w", comment.ReplyTo, domain.ErrNoReplies)
		}
		if err := publisher.checkReplyable(ctx, mergeRequest, comment.ReplyTo); err != nil {
			return domain.ReviewDraft{}, err
		}
	}
	return publisher.store.AddDraft(ctx, mergeRequest, domain.ReviewDraft{Comment: comment, HeadSHA: mergeRequest.HeadSHA})
}

// checkReplyable refuses a reply to a thread gone from the forge or one
// it takes no reply to, e.g. an outdated one: posted on the thread's line
// number, the reply would land on another line of the current diff.
func (publisher localDrafts) checkReplyable(ctx context.Context, mergeRequest domain.MergeRequest, threadID string) error {
	threads, err := publisher.poster.Threads(ctx, mergeRequest)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(threads, func(thread domain.Thread) bool { return thread.ID == threadID })
	switch {
	case index < 0:
		return fmt.Errorf("thread %s is gone from the forge: %w", threadID, domain.ErrNoReplies)
	case threads[index].NoReplies:
		return fmt.Errorf("thread %s: %w", threadID, domain.ErrOutdatedReply)
	}
	return nil
}

func (publisher localDrafts) UpdateDraft(ctx context.Context, mergeRequest domain.MergeRequest, id, body string) error {
	drafts, err := publisher.store.Drafts(ctx, mergeRequest)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(drafts, func(draft domain.ReviewDraft) bool { return draft.ID == id })
	if index < 0 {
		return fmt.Errorf("%s: %w", id, domain.ErrNoSuchDraft)
	}
	draft := drafts[index]
	if draft.Comment.ReplyTo != "" && draft.Stale(mergeRequest.HeadSHA) {
		if err := publisher.checkReplyable(ctx, mergeRequest, draft.Comment.ReplyTo); err != nil {
			return err
		}
	}
	draft.Comment.Body = body
	draft.HeadSHA = mergeRequest.HeadSHA
	return publisher.store.ReplaceDraft(ctx, mergeRequest, draft)
}

func (publisher localDrafts) DeleteDraft(ctx context.Context, mergeRequest domain.MergeRequest, id string) error {
	return publisher.store.DeleteDrafts(ctx, mergeRequest, []string{id})
}

// Submit removes the posted drafts once the forge took the review; on
// failure every draft stays.
func (publisher localDrafts) Submit(ctx context.Context, mergeRequest domain.MergeRequest, review domain.ForgeReview) error {
	drafts, err := publisher.store.Drafts(ctx, mergeRequest)
	if err != nil {
		return err
	}
	var comments []domain.DraftComment
	var postedIDs []string
	for _, draft := range drafts {
		if !draft.Stale(mergeRequest.HeadSHA) {
			comments = append(comments, draft.Comment)
			postedIDs = append(postedIDs, draft.ID)
		}
	}
	if err := publisher.poster.PostReview(ctx, mergeRequest, review, comments); err != nil {
		return err
	}
	if len(postedIDs) == 0 {
		return nil
	}
	if err := publisher.store.DeleteDrafts(ctx, mergeRequest, postedIDs); err != nil {
		return fmt.Errorf("review submitted, but its drafts are still kept: %w", err)
	}
	return nil
}
