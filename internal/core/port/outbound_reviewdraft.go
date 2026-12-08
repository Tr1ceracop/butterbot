package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// ReviewDraftStore keeps the user's review drafts on this machine, for a
// forge whose own drafts others could see. Drafts belong to a merge
// request by its Forge, APIBase, Project and Number. An ID no draft of the
// merge request has is domain.ErrNoSuchDraft.
type ReviewDraftStore interface {
	// Drafts lists the merge request's drafts oldest first; none is an
	// empty slice.
	Drafts(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.ReviewDraft, error)
	// AddDraft stores draft under a new ID and returns it with that ID.
	AddDraft(ctx context.Context, mergeRequest domain.MergeRequest, draft domain.ReviewDraft) (domain.ReviewDraft, error)
	// ReplaceDraft replaces the stored draft of draft.ID.
	ReplaceDraft(ctx context.Context, mergeRequest domain.MergeRequest, draft domain.ReviewDraft) error
	// DeleteDrafts removes the drafts of ids at once: none when one of them
	// is unknown.
	DeleteDrafts(ctx context.Context, mergeRequest domain.MergeRequest, ids []string) error
}
