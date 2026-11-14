package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// DiffRenderer shows diffs the way the host's git setup does: the user's git
// config and diff filter or pager, applied to the snapshot store.
type DiffRenderer interface {
	// RenderRange diffs two commits of a repo's snapshot store.
	RenderRange(ctx context.Context, diffRange domain.DiffRange) (domain.RenderedDiff, error)
	// RenderChange diffs an edit that is not committed anywhere.
	RenderChange(ctx context.Context, change domain.FileChange) (domain.RenderedDiff, error)
	// HostView describes `git diff` through the host's pager, for a full-screen
	// view. sideBySide fails with domain.ErrNoSideBySide unless the pager has one.
	HostView(ctx context.Context, diffRange domain.DiffRange, sideBySide bool) (domain.HostCommand, error)
}
