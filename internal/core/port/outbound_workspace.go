package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// WorkspaceSource reads the workspace root and its repos.
type WorkspaceSource interface {
	// Workspace lists the root itself if it is a git repo, else the git repos
	// directly below it; a workspace without repos is no error.
	Workspace(ctx context.Context) (domain.Workspace, error)
	// MergeBase returns where the repo's HEAD left its default branch:
	// origin/HEAD, else main, else master; domain.ErrNoDefaultBranch when none exists.
	MergeBase(ctx context.Context, repo domain.WorkspaceRepo) (string, error)
	// WorktreeBase returns where a worktree of repo left the repo's HEAD;
	// domain.ErrNoWorktree when worktree is no worktree of repo (any more).
	WorktreeBase(ctx context.Context, repo, worktree domain.WorkspaceRepo) (string, error)
}
