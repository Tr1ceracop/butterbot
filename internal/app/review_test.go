package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/git"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func revParse(t *testing.T, dir, revision string) string {
	t.Helper()
	return strings.TrimSpace(gitOutput(t, dir, "rev-parse", revision))
}

func commitFiles(t *testing.T, dir, message string, files map[string]string) {
	t.Helper()
	writeFiles(t, dir, files)
	gitCommand(t, dir, "add", "--all")
	gitCommand(t, dir, "commit", "-q", "-m", message)
}

func subjects(commits []domain.Commit) []string {
	var subjects []string
	for _, commit := range commits {
		subjects = append(subjects, commit.Subject)
	}
	return subjects
}

func TestReviewShowsTheBranchSinceItLeftOrigin(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	upstream := newRepo(t, filepath.Join(t.TempDir(), "upstream"), map[string]string{"a.txt": "1\n2\n3\n"})
	root := filepath.Join(resolvedTempDir(t), "svc")
	gitCommand(t, ".", "clone", "-q", upstream, root)
	base := revParse(t, root, "HEAD")
	commitFiles(t, upstream, "upstream moves on", map[string]string{"later.txt": "not ours\n"})
	gitCommand(t, root, "fetch", "-q")
	gitCommand(t, root, "switch", "-q", "-c", "feat/x")
	commitFiles(t, root, "first", map[string]string{"a.txt": "1\nzwei\n3\n"})
	commitFiles(t, root, "second", map[string]string{"b.txt": "new\n"})
	writeFiles(t, root, map[string]string{"a.txt": "uncommitted\n"})
	layout := layoutAt(t, root)

	review, err := newReview(layout).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	history := review.History()
	if history.Target != "origin/main" || history.Base != base || history.Head != revParse(t, root, "HEAD") || history.Repo.Branch != "feat/x" {
		t.Errorf("history %+v", history)
	}
	if got := subjects(history.Commits); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("commits %v, want oldest first", got)
	}
	first := history.Commits[0]
	if first.Parent != base || first.Author != "test" || first.AuthoredAt.IsZero() {
		t.Errorf("first commit %+v", first)
	}

	all, err := review.RenderDiff(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := diffSummary(all.Files); !slices.Equal(got, []string{"a.txt -2,+zwei", "b.txt +new"}) {
		t.Errorf("all changes %v: want the commits only, not upstream's or the worktree's", got)
	}
	parsed, err := review.Diff(ctx, "")
	if err != nil || !slices.Equal(diffSummary(parsed), diffSummary(all.Files)) {
		t.Errorf("parsed %v, %v", diffSummary(parsed), err)
	}
	second, err := review.RenderDiff(ctx, history.Commits[1].SHA)
	if err != nil || !slices.Equal(diffSummary(second.Files), []string{"b.txt +new"}) {
		t.Errorf("second commit %v, %v", diffSummary(second.Files), err)
	}
	if len(second.Rows) == 0 || second.Snapshot != history.Commits[1].SHA {
		t.Errorf("rendered rows %d, snapshot %s", len(second.Rows), second.Snapshot)
	}
	if _, err := review.RenderDiff(ctx, base); !errors.Is(err, domain.ErrNoSuchCommit) {
		t.Errorf("a commit off the branch: %v", err)
	}
}

func TestReviewTargets(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	upstream := newRepo(t, filepath.Join(t.TempDir(), "upstream"), map[string]string{"a.txt": "a\n"})
	commitFiles(t, upstream, "on main", map[string]string{"main.txt": "m\n"})
	gitCommand(t, upstream, "branch", "release", "HEAD~1")
	root := filepath.Join(resolvedTempDir(t), "svc")
	gitCommand(t, ".", "clone", "-q", upstream, root)
	releaseHead := revParse(t, root, "origin/release")
	gitCommand(t, root, "switch", "-q", "-c", "fix", "--track", "origin/release")
	commitFiles(t, root, "fix", map[string]string{"fix.txt": "f\n"})
	history := git.HistorySource{}
	repo := domain.WorkspaceRepo{Name: "svc", Path: root, Branch: "fix"}

	tracked, err := history.History(ctx, repo, "")
	if err != nil || tracked.Target != "origin/release" || tracked.Base != releaseHead || len(tracked.Commits) != 1 {
		t.Errorf("tracking another branch: %+v, %v", tracked, err)
	}
	explicit, err := history.History(ctx, repo, "main")
	if err != nil || explicit.Target != "origin/main" || explicit.Base != releaseHead {
		t.Errorf("explicit target: %+v, %v", explicit, err)
	}
	gitCommand(t, root, "branch", "local-only", "HEAD~1")
	local, err := history.History(ctx, repo, "local-only")
	if err != nil || local.Target != "local-only" || len(local.Commits) != 1 {
		t.Errorf("local target: %+v, %v", local, err)
	}
	if _, err := history.History(ctx, repo, "nowhere"); err == nil {
		t.Error("an unknown target is accepted")
	}

	gitCommand(t, root, "switch", "-q", "-c", "pushed")
	gitCommand(t, root, "config", "branch.pushed.remote", "origin")
	gitCommand(t, root, "config", "branch.pushed.merge", "refs/heads/pushed")
	own, err := history.History(ctx, domain.WorkspaceRepo{Name: "svc", Path: root, Branch: "pushed"}, "")
	if err != nil || own.Target != "origin/main" {
		t.Errorf("an upstream of the same name is the branch's own copy: %+v, %v", own, err)
	}
}

func TestReviewTargetFallsBack(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	history := git.HistorySource{}

	onMaster := filepath.Join(resolvedTempDir(t), "master")
	gitCommand(t, ".", "init", "-q", "-b", "master", onMaster)
	gitCommand(t, onMaster, "commit", "-q", "--allow-empty", "-m", "init")
	masterHead := revParse(t, onMaster, "HEAD")
	gitCommand(t, onMaster, "switch", "-q", "-c", "topic")
	gitCommand(t, onMaster, "commit", "-q", "--allow-empty", "-m", "topic")
	found, err := history.History(ctx, domain.WorkspaceRepo{Path: onMaster, Branch: "topic"}, "")
	if err != nil || found.Target != "master" || found.Base != masterHead || len(found.Commits) != 1 {
		t.Errorf("master: %+v, %v", found, err)
	}

	trunk := filepath.Join(resolvedTempDir(t), "trunk")
	gitCommand(t, ".", "init", "-q", "-b", "trunk", trunk)
	gitCommand(t, trunk, "commit", "-q", "--allow-empty", "-m", "init")
	if _, err := history.History(ctx, domain.WorkspaceRepo{Path: trunk, Branch: "trunk"}, ""); !errors.Is(err, domain.ErrNoDefaultBranch) {
		t.Errorf("trunk: %v, want ErrNoDefaultBranch", err)
	}

	unborn := filepath.Join(resolvedTempDir(t), "unborn")
	gitCommand(t, ".", "init", "-q", "-b", "main", unborn)
	if _, err := history.History(ctx, domain.WorkspaceRepo{Path: unborn, Branch: "main"}, ""); !errors.Is(err, domain.ErrNoCommits) {
		t.Errorf("unborn: %v, want ErrNoCommits", err)
	}
}

// An orphan branch shares no commit with its target: its root commit is
// diffed against the empty tree.
func TestReviewOfAnOrphanBranch(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	root := newRepo(t, resolvedTempDir(t), map[string]string{"main.txt": "m\n"})
	gitCommand(t, root, "switch", "-q", "--orphan", "pages")
	commitFiles(t, root, "root", map[string]string{"index.html": "hi\n"})
	commitFiles(t, root, "more", map[string]string{"index.html": "hi\nthere\n"})
	review, err := newReview(layoutAt(t, root)).Open(ctx, filepath.Base(root), port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	history := review.History()
	if got := subjects(history.Commits); !slices.Equal(got, []string{"root", "more"}) {
		t.Fatalf("commits %v", got)
	}
	if history.Commits[0].Parent != history.Base {
		t.Errorf("root's parent %s, base %s: both the empty tree", history.Commits[0].Parent, history.Base)
	}
	rootDiff, err := review.RenderDiff(ctx, history.Commits[0].SHA)
	if err != nil || !slices.Equal(diffSummary(rootDiff.Files), []string{"index.html +hi"}) {
		t.Errorf("root commit %v, %v", diffSummary(rootDiff.Files), err)
	}
	all, err := review.RenderDiff(ctx, "")
	if err != nil || !slices.Equal(diffSummary(all.Files), []string{"index.html +hi,+there"}) {
		t.Errorf("all changes %v, %v", diffSummary(all.Files), err)
	}
}

func TestReviewOpensAWorkspaceRepoByName(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	root := resolvedTempDir(t)
	newRepo(t, filepath.Join(root, "api"), map[string]string{"a.go": "package a\n"})
	newRepo(t, filepath.Join(root, "web"), map[string]string{"w.ts": "w\n"})
	service := newReview(layoutAt(t, root))
	repos, err := service.Repos(ctx)
	if err != nil || len(repos) != 2 || repos[0].Name != "api" || repos[1].Name != "web" {
		t.Fatalf("repos %+v, %v", repos, err)
	}
	review, err := service.Open(ctx, "web", port.ReviewOptions{})
	if err != nil || review.History().Repo.Name != "web" || len(review.History().Commits) != 0 {
		t.Errorf("web on main: %+v, %v", review, err)
	}
	if empty, err := review.RenderDiff(ctx, ""); err != nil || len(empty.Files) != 0 {
		t.Errorf("no commits: %+v, %v", empty, err)
	}
	if _, err := service.Open(ctx, "docs", port.ReviewOptions{}); !errors.Is(err, domain.ErrNoSuchRepo) {
		t.Errorf("unknown repo: %v", err)
	}
}
