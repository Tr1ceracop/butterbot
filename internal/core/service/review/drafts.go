package review

import (
	"context"
	"fmt"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func (review *branchReview) publisher() (port.ReviewPublisher, error) {
	if review.mergeRequestErr != nil {
		return nil, review.mergeRequestErr
	}
	if review.dependencies.Publisher == nil {
		return nil, domain.ErrUnknownForge
	}
	return review.dependencies.Publisher, nil
}

func (review *branchReview) Drafts(ctx context.Context) ([]domain.ReviewDraft, error) {
	publisher, err := review.publisher()
	if err != nil {
		return nil, err
	}
	return publisher.Drafts(ctx, review.mergeRequest)
}

func (review *branchReview) SaveDraft(ctx context.Context, draft domain.ReviewDraft) error {
	publisher, err := review.publisher()
	if err != nil {
		return err
	}
	review.draftsMutex.Lock()
	defer review.draftsMutex.Unlock()
	if draft.ID != "" {
		return publisher.UpdateDraft(ctx, review.mergeRequest, draft.ID, draft.Comment.Body)
	}
	if draft.Comment.ReplyTo != "" {
		_, err = publisher.CreateDraft(ctx, review.mergeRequest, draft.Comment)
		return err
	}
	if review.history.Head != review.mergeRequest.HeadSHA {
		return domain.ErrHeadMismatch
	}
	if draft.Comment.Line <= 0 {
		return fmt.Errorf("draft on %s: %w", draft.Comment.Path, domain.ErrInvalidSelection)
	}
	_, err = publisher.CreateDraft(ctx, review.mergeRequest, draft.Comment)
	return err
}

func (review *branchReview) DeleteDraft(ctx context.Context, id string) error {
	publisher, err := review.publisher()
	if err != nil {
		return err
	}
	review.draftsMutex.Lock()
	defer review.draftsMutex.Unlock()
	return publisher.DeleteDraft(ctx, review.mergeRequest, id)
}

func (review *branchReview) SetResolved(ctx context.Context, threadID string, resolved bool) error {
	if review.mergeRequestErr != nil {
		return review.mergeRequestErr
	}
	if review.dependencies.Resolver == nil {
		return domain.ErrUnknownForge
	}
	return review.dependencies.Resolver.SetResolved(ctx, review.mergeRequest, threadID, resolved)
}

// Submit holds the drafts while the forge answers, so none is added that
// the count misses.
func (review *branchReview) Submit(ctx context.Context, verdict domain.ReviewVerdict, body string) (int, error) {
	publisher, err := review.publisher()
	if err != nil {
		return 0, err
	}
	review.draftsMutex.Lock()
	defer review.draftsMutex.Unlock()
	drafts, err := publisher.Drafts(ctx, review.mergeRequest)
	if err != nil {
		return 0, err
	}
	published := 0
	for _, draft := range drafts {
		if !draft.Stale(review.mergeRequest.HeadSHA) {
			published++
		}
	}
	if verdict == domain.VerdictComment && published == 0 && strings.TrimSpace(body) == "" {
		return 0, domain.ErrEmptyReview
	}
	if err := publisher.Submit(ctx, review.mergeRequest, domain.ForgeReview{Verdict: verdict, Body: body}); err != nil {
		return 0, err
	}
	return published, nil
}
