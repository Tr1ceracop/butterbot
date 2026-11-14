package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// SnapshotStore records worktrees as commits, out of the agent's reach.
type SnapshotStore interface {
	// Take records the repo's worktree as it is, untracked files included
	// and ignored ones not, and returns the commit. The worktree's index and
	// branch stay untouched.
	Take(ctx context.Context, repo domain.WorkspaceRepo) (string, error)
	// Diff compares two commits of the repo named repo: snapshots, or commits
	// of the repo itself. It needs an earlier Take of that repo.
	Diff(ctx context.Context, repo, from, to string) ([]domain.FileDiff, error)
}
