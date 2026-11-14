package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), identityEnv()...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotStoreReusesSnapshotOfUnchangedRepo(t *testing.T) {
	ctx := context.Background()
	worktree := t.TempDir()
	runGit(t, worktree, "init", "--quiet")
	writeFile(t, filepath.Join(worktree, "notes.txt"), "one\n")
	runGit(t, worktree, "add", "notes.txt")
	runGit(t, worktree, "commit", "--quiet", "-m", "first")
	repo := domain.WorkspaceRepo{Name: "notes", Path: worktree}
	store := NewSnapshotStore(t.TempDir(), "workspace")

	take := func() string {
		t.Helper()
		commit, err := store.Take(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		return commit
	}

	first := take()
	if again := take(); again != first {
		t.Errorf("unchanged worktree: %s, then %s", first, again)
	}

	writeFile(t, filepath.Join(worktree, "notes.txt"), "two\n")
	changed := take()
	if changed == first {
		t.Error("changed file kept the snapshot")
	}
	if again := take(); again != changed {
		t.Errorf("unchanged after change: %s, then %s", changed, again)
	}

	runGit(t, worktree, "commit", "--quiet", "-am", "second")
	if committed := take(); committed == changed {
		t.Error("new HEAD kept the snapshot")
	}

	diff, err := store.Diff(ctx, "notes", first, changed)
	if err != nil || len(diff) != 1 {
		t.Errorf("diff %+v, err %v", diff, err)
	}
}
