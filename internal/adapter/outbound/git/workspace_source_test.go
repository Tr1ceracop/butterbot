package git

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func headOf(t *testing.T, dir string) string {
	t.Helper()
	output, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func TestWorktreeBaseIsWhereTheWorktreeLeftTheRepo(t *testing.T) {
	ctx := context.Background()
	repo, _, _ := newNotesRepo(t)
	forkPoint := headOf(t, repo.Path)
	worktree := domain.WorkspaceRepo{Name: repo.Name, Path: filepath.Join(repo.Path, ".claude", "worktrees", "agent-1")}
	runGit(t, repo.Path, "worktree", "add", "--quiet", "-b", "worktree-agent-1", worktree.Path)
	writeFile(t, filepath.Join(worktree.Path, "notes.txt"), "by the subagent\n")
	runGit(t, worktree.Path, "commit", "--quiet", "-am", "subagent")
	writeFile(t, filepath.Join(repo.Path, "notes.txt"), "by the main agent\n")
	runGit(t, repo.Path, "commit", "--quiet", "-am", "main")
	source := NewWorkspaceSource(repo.Path)

	base, err := source.WorktreeBase(ctx, repo, worktree)
	if err != nil || base != forkPoint {
		t.Errorf("base %s, err %v; want %s", base, err, forkPoint)
	}

	if _, err := source.WorktreeBase(ctx, repo, domain.WorkspaceRepo{Name: repo.Name, Path: t.TempDir()}); !errors.Is(err, domain.ErrNoWorktree) {
		t.Errorf("other dir: %v", err)
	}
	runGit(t, repo.Path, "worktree", "remove", "--force", worktree.Path)
	if _, err := source.WorktreeBase(ctx, repo, worktree); !errors.Is(err, domain.ErrNoWorktree) {
		t.Errorf("removed worktree: %v", err)
	}
}
