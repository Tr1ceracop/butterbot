package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// SnapshotStore records worktrees as commits, out of the agent's reach.
type SnapshotStore interface {
	// Take records the repo's worktree as it is, untracked files included
	// and ignored ones not, and returns the commit; an unchanged worktree
	// gives the previous commit. The worktree's index and branch stay untouched.
	Take(ctx context.Context, repo domain.WorkspaceRepo) (string, error)
	// Peek is Take for a look only: the commit is not kept, so it may vanish
	// in a later gc unless Keep keeps it.
	Peek(ctx context.Context, repo domain.WorkspaceRepo) (string, error)
	// Keep keeps a commit Peek returned for the repo named repo.
	Keep(ctx context.Context, repo, commit string) error
	// Diff compares two commits of the repo named repo: snapshots, or commits
	// of the repo itself. It needs an earlier Take or Peek of that repo.
	Diff(ctx context.Context, repo, from, to string) ([]domain.FileDiff, error)
	// Combine applies the changes of each step, From to To, onto base in
	// order and returns a commit of the result, not kept. Steps that changed
	// the same lines as changes in between fail with *domain.StepsConflictError.
	Combine(ctx context.Context, repo, base string, steps []domain.DiffRange) (string, error)
}
