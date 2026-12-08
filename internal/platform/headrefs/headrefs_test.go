package headrefs

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

func mustGit(t *testing.T, repoPath string, args ...string) string {
	t.Helper()
	output, err := gitexec.Run(context.Background(), repoPath, args...)
	if err != nil {
		t.Fatal(err)
	}
	return output
}

func commitOn(t *testing.T, repoPath, message string) string {
	t.Helper()
	mustGit(t, repoPath, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-q", "--allow-empty", "-m", message)
	return mustGit(t, repoPath, "rev-parse", "HEAD")
}

func TestReadPrefersTheUpstream(t *testing.T) {
	ctx := context.Background()
	repoPath := t.TempDir()
	mustGit(t, repoPath, "init", "-q")
	mustGit(t, repoPath, "remote", "add", "origin", "git@forge.example:owner/repo.git")
	mustGit(t, repoPath, "remote", "add", "upstream", "git@forge.example:upstream/repo.git")
	mustGit(t, repoPath, "config", "branch.tracked.remote", "upstream")
	mustGit(t, repoPath, "config", "branch.tracked.merge", "refs/heads/renamed")
	mustGit(t, repoPath, "config", "branch.local.remote", ".")
	mustGit(t, repoPath, "config", "branch.local.merge", "refs/heads/develop")

	cases := []struct {
		branch, wantRemote, wantURL, wantBranch string
	}{
		{"tracked", "upstream", "git@forge.example:upstream/repo.git", "renamed"},
		{"untracked", "origin", "git@forge.example:owner/repo.git", "untracked"},
		{"local", "origin", "git@forge.example:owner/repo.git", "local"},
		{"", "origin", "git@forge.example:owner/repo.git", ""},
	}
	for _, testCase := range cases {
		head, err := Read(ctx, repoPath, testCase.branch)
		if err != nil || head.RemoteName != testCase.wantRemote || head.RemoteURL != testCase.wantURL || head.Branch != testCase.wantBranch || head.SHA != "" {
			t.Errorf("Read(%q) = %+v, %v", testCase.branch, head, err)
		}
	}
	if _, err := Read(ctx, t.TempDir(), ""); err == nil {
		t.Error("Read() outside a repo succeeded")
	}
	noRemote := t.TempDir()
	mustGit(t, noRemote, "init", "-q")
	if _, err := Read(ctx, noRemote, ""); !errors.Is(err, ErrNoRemote) {
		t.Errorf("Read() without a remote: %v", err)
	}
}

func TestReadFindsTheRemoteBranchesContainingHead(t *testing.T) {
	ctx := context.Background()
	repoPath := t.TempDir()
	mustGit(t, repoPath, "init", "-q")
	mustGit(t, repoPath, "remote", "add", "origin", "git@forge.example:owner/repo.git")
	base := commitOn(t, repoPath, "base")
	head := commitOn(t, repoPath, "work")
	ahead := commitOn(t, repoPath, "more")
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/main", base)
	mustGit(t, repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/at-head", head)
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/ahead", ahead)
	mustGit(t, repoPath, "update-ref", "refs/remotes/elsewhere/at-head", head)
	mustGit(t, repoPath, "checkout", "-q", "--detach", head)

	read, err := Read(ctx, repoPath, "")
	if err != nil || read.SHA != head || !reflect.DeepEqual(read.Containing, []string{"ahead", "at-head"}) {
		t.Fatalf("Read() = %+v, %v", read, err)
	}
	read.Branch = "checked-out"
	if branches := read.SourceBranches(); !reflect.DeepEqual(branches, []string{"checked-out", "ahead", "at-head"}) {
		t.Errorf("SourceBranches() = %v", branches)
	}

	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/main", ahead)
	if read, err := Read(ctx, repoPath, ""); err != nil || len(read.Containing) != 0 {
		t.Errorf("Read() with HEAD in the default branch = %+v, %v; want no containing branches", read, err)
	}
}

func TestBelongs(t *testing.T) {
	ctx := context.Background()
	repoPath := t.TempDir()
	mustGit(t, repoPath, "init", "-q")
	mustGit(t, repoPath, "remote", "add", "origin", "git@forge.example:owner/repo.git")
	head := commitOn(t, repoPath, "work")
	later := commitOn(t, repoPath, "later")
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/develop", later)
	mustGit(t, repoPath, "checkout", "-q", "--detach", head)
	otherRoot := mustGit(t, repoPath, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit-tree", "-m", "other root", mustGit(t, repoPath, "write-tree"))
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/release", otherRoot)
	read, err := Read(ctx, repoPath, "")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name         string
		mergeRequest MergeRequest
		want         bool
	}{
		{"at HEAD", MergeRequest{HeadSHA: head, TargetBranch: "develop"}, true},
		{"ahead, target has HEAD", MergeRequest{HeadSHA: "other", TargetBranch: "develop"}, false},
		{"ahead, target lacks HEAD", MergeRequest{HeadSHA: "other", TargetBranch: "release"}, true},
		{"ahead, target never fetched", MergeRequest{HeadSHA: "other", TargetBranch: "unknown"}, true},
	}
	for _, testCase := range cases {
		if got := read.Belongs(ctx, repoPath, testCase.mergeRequest); got != testCase.want {
			t.Errorf("%s: Belongs() = %v", testCase.name, got)
		}
	}
	read.Branch = "feature"
	if !read.Belongs(ctx, repoPath, MergeRequest{SourceBranch: "feature", HeadSHA: "other", TargetBranch: "develop"}) {
		t.Error("the checked-out branch's merge request does not belong")
	}
}
