package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// MergeRequestSource reads merge requests from the forge a repo's remote is on.
type MergeRequestSource interface {
	// FindForHead returns the open merge requests, each once, whose head is
	// the repo's HEAD or, as git's remote-tracking branches tell, ahead of
	// it, and those from the checked-out branch; none is an empty slice. It
	// only reads git, never changes the repo. It fails with
	// domain.ErrUnknownForge when the remote is on no forge this source
	// serves, domain.ErrNoForgeToken when it is but no token is set, and
	// domain.ErrForgeAuth when the forge rejects the token.
	FindForHead(ctx context.Context, repo domain.WorkspaceRepo) ([]domain.MergeRequest, error)
	// Threads lists the line discussions of the merge request, outdated ones
	// included; discussions not on a line are left out.
	Threads(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.Thread, error)
	// GeneralComments lists the discussions on the merge request as a whole
	// and the summaries of its published reviews, oldest first; forge
	// events such as pushes or label changes are left out.
	GeneralComments(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.GeneralComment, error)
}

// ThreadResolver resolves and unresolves a merge request's discussions on
// its forge, at once, as its web page does.
type ThreadResolver interface {
	// SetResolved marks the Thread or GeneralComment of threadID resolved
	// or not; domain.ErrNotResolvable for one the forge does not resolve.
	SetResolved(ctx context.Context, mergeRequest domain.MergeRequest, threadID string, resolved bool) error
}

// ReviewPublisher writes the user's review of a merge request on its
// forge: draft comments visible only to the user until Submit publishes
// them at once. A forge that keeps drafts privately keeps them; for one
// that would show them to others, they stay on this machine, each with the
// head it was written on (domain.ReviewDraft.Stale). Drafts are anchored
// on the merge request's BaseSHA..HeadSHA. An ID no draft has is
// domain.ErrNoSuchDraft.
type ReviewPublisher interface {
	// Drafts lists the user's drafts on the merge request, oldest first,
	// each one Submit publishes: on lines, replies, and, on a forge that
	// has them, ones on the merge request as a whole (neither Line nor
	// ReplyTo); none is an empty slice.
	Drafts(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.ReviewDraft, error)
	// CreateDraft adds a line draft, or with comment.ReplyTo a reply;
	// domain.ErrNoReplies for a reply the forge cannot thread,
	// domain.ErrOutdatedReply for one to an outdated thread it would put
	// on another line.
	CreateDraft(ctx context.Context, mergeRequest domain.MergeRequest, comment domain.DraftComment) (domain.ReviewDraft, error)
	// UpdateDraft replaces a draft's text; its lines stay, a stale draft
	// now anchored on the merge request's head.
	UpdateDraft(ctx context.Context, mergeRequest domain.MergeRequest, id, body string) error
	DeleteDraft(ctx context.Context, mergeRequest domain.MergeRequest, id string) error
	// Submit publishes the drafts that are not stale with the review's
	// summary and verdict, or without such drafts the summary and verdict
	// alone; stale drafts stay drafts.
	Submit(ctx context.Context, mergeRequest domain.MergeRequest, review domain.ForgeReview) error
}
