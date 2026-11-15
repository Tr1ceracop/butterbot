package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func newNotesRepo(t *testing.T) (domain.WorkspaceRepo, *SnapshotStore, string) {
	t.Helper()
	worktree := t.TempDir()
	runGit(t, worktree, "init", "--quiet")
	writeFile(t, filepath.Join(worktree, "notes.txt"), "one\ntwo\nthree\nfour\nfive\nsix\n")
	runGit(t, worktree, "add", "notes.txt")
	runGit(t, worktree, "commit", "--quiet", "-m", "first")
	snapshotDir := t.TempDir()
	return domain.WorkspaceRepo{Name: "notes", Path: worktree}, NewSnapshotStore(snapshotDir, "workspace"), snapshotDir
}

func refCount(t *testing.T, snapshotDir string) int {
	t.Helper()
	output, err := exec.Command("git", "-C", filepath.Join(snapshotDir, "notes.git"), "for-each-ref", "refs/butterbot").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(output), "\n")
}

func TestSnapshotStorePeekKeepsNothingUntilKept(t *testing.T) {
	ctx := context.Background()
	repo, store, snapshotDir := newNotesRepo(t)
	writeFile(t, filepath.Join(repo.Path, "notes.txt"), "changed\n")
	peeked, err := store.Peek(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if count := refCount(t, snapshotDir); count != 0 {
		t.Errorf("peek kept %d refs", count)
	}
	if again, _ := store.Peek(ctx, repo); again != peeked {
		t.Errorf("unchanged worktree peeked %s, then %s", peeked, again)
	}
	taken, err := store.Take(ctx, repo)
	if err != nil || taken != peeked {
		t.Errorf("take after peek %s, %v; want the peeked commit %s", taken, err, peeked)
	}
	if count := refCount(t, snapshotDir); count != 1 {
		t.Errorf("take kept %d refs, want 1", count)
	}

	writeFile(t, filepath.Join(repo.Path, "notes.txt"), "changed again\n")
	peeked, _ = store.Peek(ctx, repo)
	if err := store.Keep(ctx, "notes", peeked); err != nil {
		t.Fatal(err)
	}
	if count := refCount(t, snapshotDir); count != 2 {
		t.Errorf("keep left %d refs, want 2", count)
	}
}

func TestSnapshotStoreCombinesStepsWithoutTheChangesInBetween(t *testing.T) {
	ctx := context.Background()
	repo, store, _ := newNotesRepo(t)
	notes := filepath.Join(repo.Path, "notes.txt")
	take := func() string {
		t.Helper()
		commit, err := store.Take(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		return commit
	}
	start := take()
	writeFile(t, notes, "ONE\ntwo\nthree\nfour\nfive\nsix\n")
	afterOwn := take()
	writeFile(t, notes, "ONE\ntwo\nthree\nFOUR\nfive\nsix\n")
	writeFile(t, filepath.Join(repo.Path, "other.txt"), "by someone else\n")
	beforeOwn := take()
	writeFile(t, notes, "ONE\ntwo\nthree\nFOUR\nfive\nSIX\n")
	end := take()

	steps := []domain.DiffRange{{Repo: "notes", From: start, To: afterOwn}, {Repo: "notes", From: beforeOwn, To: end}}
	combined, err := store.Combine(ctx, "notes", start, steps)
	if err != nil {
		t.Fatal(err)
	}
	files, err := store.Diff(ctx, "notes", start, combined)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path() != "notes.txt" {
		t.Fatalf("combined diff %+v; want only notes.txt", files)
	}
	var changed []string
	for _, hunk := range files[0].Hunks {
		for _, line := range hunk.Lines {
			if line.Kind == domain.LineAdded {
				changed = append(changed, line.Text)
			}
		}
	}
	if strings.Join(changed, ",") != "ONE,SIX" {
		t.Errorf("added lines %v; want the own steps' ONE and SIX, not FOUR", changed)
	}

	writeFile(t, notes, "ONE\ntwo\nthree\nFOUR\nfive\nsix?\n")
	conflicting := take()
	steps = []domain.DiffRange{{Repo: "notes", From: start, To: afterOwn}, {Repo: "notes", From: end, To: conflicting}}
	var conflict *domain.StepsConflictError
	if _, err := store.Combine(ctx, "notes", start, steps); !errors.As(err, &conflict) || conflict.Paths[0] != "notes.txt" {
		t.Errorf("conflicting steps: %v", err)
	}
}

func treeEntries(t *testing.T, snapshotDir, commit string) string {
	t.Helper()
	output, err := exec.Command("git", "-C", filepath.Join(snapshotDir, "notes.git"), "ls-tree", "-r", commit).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func TestSnapshotStoreLeavesOutTheReposNestedWorktrees(t *testing.T) {
	ctx := context.Background()
	repo, store, snapshotDir := newNotesRepo(t)
	nestedPath := filepath.Join(repo.Path, ".claude", "worktrees", "agent-1")

	// A nested repo of its own is an embedded repo, as before.
	if err := os.MkdirAll(nestedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, nestedPath, "init", "--quiet")
	writeFile(t, filepath.Join(nestedPath, "other.txt"), "other\n")
	runGit(t, nestedPath, "add", "other.txt")
	runGit(t, nestedPath, "commit", "--quiet", "-m", "other")
	embedded, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if entries := treeEntries(t, snapshotDir, embedded); !strings.Contains(entries, "160000 commit") {
		t.Fatalf("embedded repo missing:\n%s", entries)
	}

	// Replaced by a worktree of the repo, it is left out, also from the cached index.
	if err := os.RemoveAll(nestedPath); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo.Path, "worktree", "add", "--quiet", "-b", "agent-1", nestedPath)
	writeFile(t, filepath.Join(nestedPath, "notes.txt"), "changed in the worktree\n")
	writeFile(t, filepath.Join(repo.Path, "notes.txt"), "changed in the repo\n")
	snapshot, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	entries := treeEntries(t, snapshotDir, snapshot)
	if strings.Contains(entries, ".claude") || strings.Count(entries, "\n") != 1 {
		t.Errorf("snapshot holds more than notes.txt:\n%s", entries)
	}
	diff, err := store.Diff(ctx, "notes", embedded, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, file := range diff {
		paths = append(paths, file.Path())
	}
	if strings.Join(paths, " ") != ".claude/worktrees/agent-1 notes.txt" {
		t.Errorf("diff paths %v", paths)
	}
}
