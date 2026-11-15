// Package git reads the workspace's repos and records and renders snapshots
// of their worktrees, all through the git CLI.
package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

type WorkspaceSource struct {
	root string
}

var _ port.WorkspaceSource = (*WorkspaceSource)(nil)

func NewWorkspaceSource(root string) *WorkspaceSource {
	return &WorkspaceSource{root: root}
}

func (source *WorkspaceSource) Workspace(ctx context.Context) (domain.Workspace, error) {
	workspace := domain.Workspace{Root: source.root}
	if isRepoRoot(ctx, source.root) {
		workspace.Repos = []domain.WorkspaceRepo{source.repoAt(ctx, source.root)}
		return workspace, nil
	}
	dirEntries, err := os.ReadDir(source.root)
	if err != nil {
		return domain.Workspace{}, err
	}
	for _, dirEntry := range dirEntries {
		if !dirEntry.IsDir() {
			continue
		}
		candidate := filepath.Join(source.root, dirEntry.Name())
		if _, err := os.Stat(filepath.Join(candidate, ".git")); err != nil {
			continue
		}
		if isRepoRoot(ctx, candidate) {
			workspace.Repos = append(workspace.Repos, source.repoAt(ctx, candidate))
		}
	}
	return workspace, nil
}

func (source *WorkspaceSource) repoAt(ctx context.Context, path string) domain.WorkspaceRepo {
	branch, _ := gitexec.Run(ctx, path, "symbolic-ref", "--short", "--quiet", "HEAD")
	return domain.WorkspaceRepo{Name: filepath.Base(path), Path: path, Branch: branch}
}

// isRepoRoot is false for a directory merely inside a repo, e.g. below a
// home directory that is itself a dotfiles worktree.
func isRepoRoot(ctx context.Context, dir string) bool {
	topLevel, err := gitexec.Run(ctx, dir, "rev-parse", "--show-toplevel")
	return err == nil && topLevel != "" && sameDir(topLevel, dir)
}

// MergeBase diffs an unborn HEAD against the empty tree, so a fresh repo
// shows all its files as added.
func (source *WorkspaceSource) MergeBase(ctx context.Context, repo domain.WorkspaceRepo) (string, error) {
	if born, _ := gitexec.Succeeds(ctx, repo.Path, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); !born {
		emptyTree, err := gitexec.Run(ctx, repo.Path, "hash-object", "-t", "tree", os.DevNull)
		return emptyTree, err
	}
	defaultBranch, err := defaultBranch(ctx, repo.Path)
	if err != nil {
		return "", err
	}
	return gitexec.Run(ctx, repo.Path, "merge-base", "HEAD", defaultBranch)
}

func defaultBranch(ctx context.Context, repoPath string) (string, error) {
	if originHead, err := gitexec.Run(ctx, repoPath, "symbolic-ref", "--short", "--quiet", "refs/remotes/origin/HEAD"); err == nil && originHead != "" {
		return originHead, nil
	}
	for _, candidate := range []string{"main", "master"} {
		exists, err := gitexec.Succeeds(ctx, repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+candidate+"^{commit}")
		if err != nil {
			return "", err
		}
		if exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: %w", repoPath, domain.ErrNoDefaultBranch)
}

func sameDir(left, right string) bool {
	leftInfo, leftErr := os.Stat(left)
	rightInfo, rightErr := os.Stat(right)
	return leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo)
}

func (source *WorkspaceSource) WorktreeBase(ctx context.Context, repo, worktree domain.WorkspaceRepo) (string, error) {
	paths, err := worktreePaths(ctx, repo.Path)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(paths, func(path string) bool { return sameDir(path, worktree.Path) }) {
		return "", fmt.Errorf("%s: %w", worktree.Path, domain.ErrNoWorktree)
	}
	worktreeHead, err := gitexec.Run(ctx, worktree.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	return gitexec.Run(ctx, repo.Path, "merge-base", worktreeHead, "HEAD")
}
