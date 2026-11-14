package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/git"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestSnapshotsEndToEnd(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	upstream := newRepo(t, filepath.Join(t.TempDir(), "upstream"), map[string]string{"keep.txt": "1\n2\n3\n", "gone.txt": "bye\n", ".gitignore": "*.log\n"})
	root := filepath.Join(resolvedTempDir(t), "svc")
	gitCommand(t, ".", "clone", "-q", upstream, root)
	gitCommand(t, root, "switch", "-q", "-c", "feat/x")
	writeFiles(t, root, map[string]string{"committed.txt": "on the branch\n"})
	gitCommand(t, root, "add", "committed.txt")
	gitCommand(t, root, "commit", "-q", "-m", "branch work")
	layout := layoutAt(t, root)

	workspace, err := git.NewWorkspaceSource(root).Workspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.WorkspaceRepo{{Name: "svc", Path: root, Branch: "feat/x"}}
	if !slices.Equal(workspace.Repos, want) {
		t.Fatalf("repos %+v, want %+v", workspace.Repos, want)
	}
	repo := workspace.Repos[0]
	base, err := git.NewWorkspaceSource(root).MergeBase(ctx, repo)
	if upstreamHead := strings.TrimSpace(gitOutput(t, upstream, "rev-parse", "HEAD")); err != nil || base != upstreamHead {
		t.Fatalf("merge base %q, %v; want origin's %s", base, err, upstreamHead)
	}
	head := strings.TrimSpace(gitOutput(t, root, "rev-parse", "HEAD"))

	writeFiles(t, root, map[string]string{"keep.txt": "1\nzwei\n3\n", "new.txt": "fresh\n", "debug.log": "ignored\n"})
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, root, "add", "keep.txt")
	statusBefore := gitOutput(t, root, "status", "--porcelain")
	if strings.Contains(statusBefore, ".butterbot") {
		t.Errorf("state dir shows in git status:\n%s", statusBefore)
	}

	store := git.NewSnapshotStore(layout.SnapshotsDir(), layout.WorkspaceKey())
	first, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if status := gitOutput(t, root, "status", "--porcelain"); status != statusBefore {
		t.Errorf("snapshot changed the worktree status:\n%s\nwas\n%s", status, statusBefore)
	}
	if now := strings.TrimSpace(gitOutput(t, root, "rev-parse", "HEAD")); now != head {
		t.Errorf("snapshot moved HEAD to %s", now)
	}

	files, err := store.Diff(ctx, "svc", base, first)
	if err != nil {
		t.Fatal(err)
	}
	wantSummary := []string{"committed.txt +on the branch", "gone.txt -bye", "keep.txt -2,+zwei", "new.txt +fresh"}
	if got := diffSummary(files); !slices.Equal(got, wantSummary) {
		t.Errorf("branch diff %v, want %v", got, wantSummary)
	}

	writeFiles(t, root, map[string]string{"new.txt": "fresh\nmore\n"})
	second, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	files, err = store.Diff(ctx, "svc", first, second)
	if err != nil {
		t.Fatal(err)
	}
	if got := diffSummary(files); !slices.Equal(got, []string{"new.txt +more"}) {
		t.Errorf("turn diff %v", got)
	}
	unchanged, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if files, err := store.Diff(ctx, "svc", second, unchanged); err != nil || len(files) != 0 {
		t.Errorf("unchanged worktree diffs as %v, %v", files, err)
	}

	snapshotRepo := filepath.Join(layout.SnapshotsDir(), "svc.git")
	refPrefix := "refs/butterbot/" + layout.WorkspaceKey() + "/"
	refs := gitOutput(t, snapshotRepo, "for-each-ref", "--format=%(refname)", refPrefix)
	for _, commit := range []string{first, second} {
		if !strings.Contains(refs, refPrefix+commit) {
			t.Errorf("no ref keeps snapshot %s:\n%s", commit, refs)
		}
	}
	if parent := strings.TrimSpace(gitOutput(t, snapshotRepo, "rev-parse", first+"^")); parent != head {
		t.Errorf("snapshot parent %s, want HEAD %s", parent, head)
	}
	if strings.Contains(gitOutput(t, root, "for-each-ref"), "butterbot") {
		t.Error("snapshot refs leaked into the repo")
	}
	if tree := gitOutput(t, snapshotRepo, "ls-tree", "-r", "--name-only", second); strings.Contains(tree, ".butterbot") || strings.Contains(tree, "debug.log") {
		t.Errorf("snapshot holds state or ignored files:\n%s", tree)
	}
	alternates, err := os.ReadFile(filepath.Join(snapshotRepo, "objects", "info", "alternates"))
	if err != nil || strings.TrimSpace(string(alternates)) != filepath.Join(root, ".git", "objects") {
		t.Errorf("alternates %q, %v", alternates, err)
	}
}

func TestSnapshotOfLinkedWorktreeBorrowsTheCommonObjects(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	mainCheckout := newRepo(t, filepath.Join(resolvedTempDir(t), "main"), map[string]string{"a.txt": "a\n"})
	root := resolvedTempDir(t)
	linked := filepath.Join(root, "linked")
	gitCommand(t, mainCheckout, "worktree", "add", "-q", "-b", "feat/linked", linked)
	layout := layoutAt(t, root)

	workspace, err := git.NewWorkspaceSource(root).Workspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.WorkspaceRepo{{Name: "linked", Path: linked, Branch: "feat/linked"}}; !slices.Equal(workspace.Repos, want) {
		t.Fatalf("repos %+v, want %+v", workspace.Repos, want)
	}
	store := git.NewSnapshotStore(layout.SnapshotsDir(), layout.WorkspaceKey())
	writeFiles(t, linked, map[string]string{"a.txt": "b\n"})
	snapshot, err := store.Take(ctx, workspace.Repos[0])
	if err != nil {
		t.Fatal(err)
	}
	base, err := git.NewWorkspaceSource(root).MergeBase(ctx, workspace.Repos[0])
	if err != nil {
		t.Fatal(err)
	}
	files, err := store.Diff(ctx, "linked", base, snapshot)
	if err != nil || !slices.Equal(diffSummary(files), []string{"a.txt -a,+b"}) {
		t.Errorf("diff %v, %v", diffSummary(files), err)
	}
	alternates, err := os.ReadFile(filepath.Join(layout.SnapshotsDir(), "linked.git", "objects", "info", "alternates"))
	if err != nil || strings.TrimSpace(string(alternates)) != filepath.Join(mainCheckout, ".git", "objects") {
		t.Errorf("alternates %q, %v", alternates, err)
	}
}

func TestMergeBaseFallsBack(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()

	onMaster := filepath.Join(resolvedTempDir(t), "master")
	gitCommand(t, ".", "init", "-q", "-b", "master", onMaster)
	gitCommand(t, onMaster, "commit", "-q", "--allow-empty", "-m", "init")
	masterHead := strings.TrimSpace(gitOutput(t, onMaster, "rev-parse", "HEAD"))
	gitCommand(t, onMaster, "switch", "-q", "-c", "topic")
	gitCommand(t, onMaster, "commit", "-q", "--allow-empty", "-m", "topic")
	base, err := git.NewWorkspaceSource(onMaster).MergeBase(ctx, domain.WorkspaceRepo{Path: onMaster})
	if err != nil || base != masterHead {
		t.Errorf("master: merge base %q, %v; want %s", base, err, masterHead)
	}

	trunk := filepath.Join(resolvedTempDir(t), "trunk")
	gitCommand(t, ".", "init", "-q", "-b", "trunk", trunk)
	gitCommand(t, trunk, "commit", "-q", "--allow-empty", "-m", "init")
	if _, err := git.NewWorkspaceSource(trunk).MergeBase(ctx, domain.WorkspaceRepo{Path: trunk}); !errors.Is(err, domain.ErrNoDefaultBranch) {
		t.Errorf("trunk: %v, want ErrNoDefaultBranch", err)
	}

	unborn := resolvedTempDir(t)
	gitCommand(t, ".", "init", "-q", "-b", "main", unborn)
	writeFiles(t, unborn, map[string]string{"first.txt": "1\n"})
	layout := layoutAt(t, unborn)
	repo := domain.WorkspaceRepo{Name: "unborn", Path: unborn}
	base, err = git.NewWorkspaceSource(unborn).MergeBase(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	store := git.NewSnapshotStore(layout.SnapshotsDir(), layout.WorkspaceKey())
	snapshot, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	files, err := store.Diff(ctx, "unborn", base, snapshot)
	if err != nil || !slices.Equal(diffSummary(files), []string{"first.txt +1"}) {
		t.Errorf("unborn diff %v, %v", diffSummary(files), err)
	}
}
