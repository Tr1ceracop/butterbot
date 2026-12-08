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
	// WorktreeBase returns where a worktree of repo left the repo's HEAD;
	// domain.ErrNoWorktree when worktree is no worktree of repo (any more).
	WorktreeBase(ctx context.Context, repo, worktree domain.WorkspaceRepo) (string, error)
}

// RepoRemoteSource reads where a repo's forge remote points: the remote
// its branch tracks, else origin.
type RepoRemoteSource interface {
	// Remote fails with domain.ErrUnknownForge when the repo has no such
	// remote or its URL names no host.
	Remote(ctx context.Context, repo domain.WorkspaceRepo) (domain.RepoRemote, error)
}
