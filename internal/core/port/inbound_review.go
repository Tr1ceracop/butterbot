package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type ReviewOptions struct {
	// Target is the branch to compare with, see BranchHistorySource.History;
	// empty picks the merge request's target, else the upstream or the
	// default branch.
	Target string
}

// Review reviews the branches checked out in the workspace's repos: their
// commits and what each changed.
type Review interface {
	Repos(ctx context.Context) ([]domain.WorkspaceRepo, error)
	// Open reads the history of the checked-out branch of the repo named
	// repo and looks up the open merge requests of its HEAD; one found is
	// the review's merge request, of several one is to be chosen.
	// domain.ErrNoSuchRepo when the workspace has none of that name. A
	// failing lookup only leaves the review without a merge request.
	Open(ctx context.Context, repo string, options ReviewOptions) (BranchReview, error)
}

// BranchReview is one repo's branch under review. Its diffs select a commit
// by SHA; an empty commit stands for all changes, Base..Head.
type BranchReview interface {
	History() domain.BranchHistory
	// Range is the commits the diff of commit compares: Parent..SHA for a
	// commit, Base..Head for all changes; domain.ErrNoSuchCommit for a
	// commit not in History.
	Range(commit string) (domain.DiffRange, error)
	Diff(ctx context.Context, commit string) ([]domain.FileDiff, error)
	// RenderDiff is Diff coloured like the host shows it. It runs git and the
	// diff filter: keep it off the UI loop.
	RenderDiff(ctx context.Context, commit string) (domain.RenderedDiff, error)
	// MergeRequest is the review's merge request. The error says why there
	// is none: it wraps domain.ErrForgeConfig, ErrUnknownForge (maybe in a
	// domain.ForgeHostError naming the host), ErrNoForgeToken, ErrForgeAuth,
	// ErrNoMergeRequest, ErrMergeRequestNotChosen, or is another failure,
	// e.g. network.
	MergeRequest() (domain.MergeRequest, error)
	// MergeRequestCandidates are the open merge requests found for HEAD,
	// those at HEAD first, then those ahead of it.
	MergeRequestCandidates() []domain.MergeRequestCandidate
	// ChooseMergeRequest returns the review with the candidate at index as
	// its merge request: its target (unless ReviewOptions named one),
	// threads and drafts. The review it is called on stays as it is.
	ChooseMergeRequest(ctx context.Context, index int) (BranchReview, error)
	// Threads reads the merge request's line discussions from the forge,
	// outdated ones included; MergeRequest's error without one.
	Threads(ctx context.Context) ([]domain.Thread, error)
	// GeneralComments reads the merge request's comments that are not on
	// a line, oldest first; MergeRequest's error without one.
	GeneralComments(ctx context.Context) ([]domain.GeneralComment, error)
	// HeadComparison relates History().Head to the merge request's head;
	// domain.HeadUnknown without a merge request.
	HeadComparison() domain.HeadComparison
	// Drafts reads the user's draft comments on the merge request;
	// MergeRequest's error without one.
	Drafts(ctx context.Context) ([]domain.ReviewDraft, error)
	// SaveDraft creates the draft, or with an ID replaces that draft's text
	// and anchors a stale one on the merge request's head. Creating a line
	// draft fails with domain.ErrHeadMismatch unless History().Head is the
	// merge request's head, as only then the diff shown is the one the
	// forge anchors comments on; a reply (Comment.ReplyTo) is anchored by
	// its thread and may be written on any checkout, but fails with
	// domain.ErrNoReplies or domain.ErrOutdatedReply where the forge takes
	// none.
	SaveDraft(ctx context.Context, draft domain.ReviewDraft) error
	DeleteDraft(ctx context.Context, id string) error
	// SetResolved resolves or unresolves the thread or general comment of
	// threadID on the forge at once; MergeRequest's error without one.
	SetResolved(ctx context.Context, threadID string, resolved bool) error
	// Submit publishes the user's review on the forge: its drafts with
	// verdict and body, stale drafts (domain.ReviewDraft.Stale) left as
	// drafts. It returns how many drafts it published;
	// domain.ErrEmptyReview for a comment review without such drafts or
	// body.
	Submit(ctx context.Context, verdict domain.ReviewVerdict, body string) (int, error)
}
