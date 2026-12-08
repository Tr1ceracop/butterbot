package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// forgejoState is what fakeForgejo serves and was sent. Set headSHA before
// the first request.
type forgejoState struct {
	requests atomic.Int32
	headSHA  string
	mutex    sync.Mutex
	// posted are the reviews POSTed, as JSON objects.
	posted []map[string]any
	// morePulls are served after #12 on the first page.
	morePulls []map[string]any
}

// fakeForgejo has one open pull request, from feat/x into release, with a
// review of one line comment and a pending review started in the web UI;
// it answers only the token "secret". The only write it takes is posting a
// review.
func fakeForgejo(t *testing.T, state *forgejoState) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		state.requests.Add(1)
		if request.Header.Get("Authorization") != "token secret" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		state.mutex.Lock()
		defer state.mutex.Unlock()
		if request.Method != http.MethodGet {
			postReview(t, state, writer, request)
			return
		}
		headSHA := state.headSHA
		firstPage := request.URL.Query().Get("page") == "1"
		var answer any
		switch request.URL.Path {
		case "/api/v1/repos/owner/repo":
			answer = map[string]any{"id": 1, "full_name": "owner/repo", "name": "repo"}
		case "/api/v1/repos/owner/repo/pulls":
			answer = []map[string]any{}
			if firstPage {
				answer = []map[string]any{{
					"number": 12, "title": "Add zwei", "body": "Why **zwei**.", "state": "open",
					"user":       map[string]any{"login": "alice"},
					"html_url":   "http://forge/owner/repo/pulls/12",
					"merge_base": "base",
					"head":       map[string]any{"ref": "feat/x", "sha": headSHA, "repo_id": 1},
					"base":       map[string]any{"ref": "release", "sha": "start", "repo_id": 1, "repo": map[string]any{"full_name": "owner/repo"}},
				}}
				answer = append(answer.([]map[string]any), state.morePulls...)
			}
		case "/api/v1/repos/owner/repo/pulls/12/reviews":
			reviews := []map[string]any{}
			if firstPage {
				reviews = append(reviews,
					map[string]any{"id": 5, "state": "COMMENT", "commit_id": headSHA, "comments_count": 1},
					map[string]any{"id": 7, "state": "PENDING", "user": map[string]any{"login": "me"}, "commit_id": headSHA, "comments_count": 1})
			}
			answer = reviews
		case "/api/v1/repos/owner/repo/pulls/12/reviews/5/comments":
			answer = []map[string]any{{"id": 50, "path": "a.txt", "position": 2, "body": "why zwei?", "user": map[string]any{"login": "bob"}}}
		case "/api/v1/repos/owner/repo/issues/12/comments":
			answer = []map[string]any{{"id": 60, "body": "thanks!", "user": map[string]any{"login": "carol"}, "created_at": "2026-11-29T17:29:05Z"}}
		default:
			t.Errorf("unexpected request %s", request.URL)
			http.NotFound(writer, request)
			return
		}
		json.NewEncoder(writer).Encode(answer)
	}))
	t.Cleanup(server.Close)
	return server
}

func postReview(t *testing.T, state *forgejoState, writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost || request.URL.Path != "/api/v1/repos/owner/repo/pulls/12/reviews" {
		t.Errorf("unexpected %s %s", request.Method, request.URL)
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var payload map[string]any
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
		t.Errorf("review payload: %v", err)
	}
	state.posted = append(state.posted, payload)
	json.NewEncoder(writer).Encode(map[string]any{"id": 6, "state": payload["event"]})
}

func writeForgesConfig(t *testing.T, content string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "butterbot")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "forges.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// branchOnForge clones a repo with main and release, branches feat/x off
// release, then points origin at remoteURL.
func branchOnForge(t *testing.T, remoteURL string) string {
	upstream := newRepo(t, filepath.Join(t.TempDir(), "upstream"), map[string]string{"a.txt": "1\n2\n3\n"})
	gitCommand(t, upstream, "branch", "release")
	commitFiles(t, upstream, "main moves on", map[string]string{"main.txt": "m\n"})
	root := filepath.Join(resolvedTempDir(t), "svc")
	gitCommand(t, ".", "clone", "-q", upstream, root)
	gitCommand(t, root, "switch", "-q", "-c", "feat/x", "origin/release")
	gitCommand(t, root, "branch", "-q", "--unset-upstream")
	commitFiles(t, root, "zwei", map[string]string{"a.txt": "1\nzwei\n3\n"})
	gitCommand(t, root, "remote", "set-url", "origin", remoteURL)
	return root
}

func TestReviewFindsTheMergeRequestOnAConfiguredForgejo(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	server := fakeForgejo(t, &forgejoState{headSHA: "head"})
	host := strings.TrimPrefix(server.URL, "http://")
	root := branchOnForge(t, server.URL+"/owner/repo.git")
	writeForgesConfig(t, `{"forges": [{"host": "`+host+`", "type": "forgejo", "url": "`+server.URL+`", "token_command": "echo secret"}]}`)

	review, err := newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mergeRequest, err := review.MergeRequest()
	if err != nil || mergeRequest.Number != 12 || mergeRequest.Author != "alice" || mergeRequest.APIBase != server.URL || mergeRequest.State != "open" {
		t.Fatalf("MergeRequest() = %+v, %v", mergeRequest, err)
	}
	if history := review.History(); history.Target != "origin/release" || len(history.Commits) != 1 {
		t.Errorf("history %+v: want the merge request's target", history)
	}
	threads, err := review.Threads(ctx)
	if err != nil || len(threads) != 1 || threads[0].Path != "a.txt" || threads[0].Line != 2 || threads[0].Comments[0].Author != "bob" {
		t.Errorf("Threads() = %+v, %v", threads, err)
	}
	general, err := review.GeneralComments(ctx)
	if err != nil || len(general) != 1 || general[0].Comments[0].Author != "carol" || general[0].Comments[0].Body != "thanks!" {
		t.Errorf("GeneralComments() = %+v, %v", general, err)
	}
}

func TestReviewWithoutForgeStillOpens(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	state := &forgejoState{headSHA: "head"}
	server := fakeForgejo(t, state)
	root := branchOnForge(t, server.URL+"/owner/repo.git")

	cases := []struct {
		name   string
		config string
		want   error
	}{
		{"no forges.json", "", domain.ErrUnknownForge},
		{"host not listed", `{"forges": [{"host": "git.example", "type": "forgejo", "token": "secret"}]}`, domain.ErrUnknownForge},
		{"invalid forges.json", `{"forges": [{"host": "git.example"}]}`, domain.ErrForgeConfig},
		{"token rejected", `{"forges": [{"host": "` + strings.TrimPrefix(server.URL, "http://") + `", "type": "forgejo", "url": "` + server.URL + `", "token": "stale"}]}`, domain.ErrForgeAuth},
	}
	for _, testCase := range cases {
		if testCase.config != "" {
			writeForgesConfig(t, testCase.config)
		}
		review, err := newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
		if err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		if _, err := review.MergeRequest(); !errors.Is(err, testCase.want) {
			t.Errorf("%s: MergeRequest() err = %v, want %v", testCase.name, err, testCase.want)
		}
		if review.History().Target != "origin/main" {
			t.Errorf("%s: target %s", testCase.name, review.History().Target)
		}
	}
	if got := state.requests.Load(); got != 1 {
		t.Errorf("forge got %d requests, want only the rejected one", got)
	}
}

func TestReviewKeepsForgejoDraftsLocalUntilSubmitted(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	state := &forgejoState{}
	server := fakeForgejo(t, state)
	root := branchOnForge(t, server.URL+"/owner/repo.git")
	firstHead := revParse(t, root, "HEAD")
	state.headSHA = firstHead
	host := strings.TrimPrefix(server.URL, "http://")
	writeForgesConfig(t, `{"forges": [{"host": "`+host+`", "type": "forgejo", "url": "`+server.URL+`", "token": "secret"}]}`)
	layout := layoutAt(t, root)

	review, err := newReview(layout).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if comparison := review.HeadComparison(); comparison.Relation != domain.HeadPushed {
		t.Errorf("comparison %+v", comparison)
	}
	requestsBefore := state.requests.Load()
	for _, comment := range []domain.DraftComment{
		{Path: "a.txt", Side: domain.SideNew, Line: 2, Body: "why zwei?"},
		{Path: "a.txt", Side: domain.SideOld, Line: 2, Body: "keep 2"},
		{Path: "a.txt", Side: domain.SideNew, Line: 1, Body: "dropped"},
	} {
		if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: comment}); err != nil {
			t.Fatal(err)
		}
	}
	if got := state.requests.Load(); got != requestsBefore {
		t.Errorf("saving drafts sent %d requests", got-requestsBefore)
	}
	if entries, err := os.ReadDir(layout.DraftsDir()); err != nil || len(entries) != 1 {
		t.Errorf("drafts dir holds %v, %v; want the merge request's file", entries, err)
	}

	reopened, err := newReview(layout).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	requestsBefore = state.requests.Load()
	drafts, err := reopened.Drafts(ctx)
	want := []domain.ReviewDraft{
		{ID: "1", HeadSHA: firstHead, Comment: domain.DraftComment{Path: "a.txt", Side: domain.SideNew, Line: 2, Body: "why zwei?"}},
		{ID: "2", HeadSHA: firstHead, Comment: domain.DraftComment{Path: "a.txt", Side: domain.SideOld, Line: 2, Body: "keep 2"}},
		{ID: "3", HeadSHA: firstHead, Comment: domain.DraftComment{Path: "a.txt", Side: domain.SideNew, Line: 1, Body: "dropped"}},
	}
	if err != nil || !reflect.DeepEqual(drafts, want) {
		t.Fatalf("drafts after reopening: %+v, %v", drafts, err)
	}
	if err := reopened.SaveDraft(ctx, domain.ReviewDraft{ID: "2", Comment: domain.DraftComment{Body: "keep the 2"}}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.DeleteDraft(ctx, "3"); err != nil {
		t.Fatal(err)
	}
	if drafts, _ := reopened.Drafts(ctx); len(drafts) != 2 || drafts[1].Comment.Body != "keep the 2" {
		t.Errorf("after edit and delete: %+v", drafts)
	}
	if got := state.requests.Load(); got != requestsBefore || len(state.posted) != 0 {
		t.Errorf("drafts reached the forge: %d requests, posted %#v", got-requestsBefore, state.posted)
	}
	if threads, err := reopened.Threads(ctx); err != nil || len(threads) != 1 || threads[0].Comments[0].Author != "bob" {
		t.Errorf("Threads() = %+v, %v: a pending review from the web UI must not show", threads, err)
	}

	commitFiles(t, root, "drei", map[string]string{"a.txt": "1\nzwei\ndrei\n"})
	state.headSHA = revParse(t, root, "HEAD")
	moved, err := newReview(layout).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	drafts, _ = moved.Drafts(ctx)
	if len(drafts) != 2 || !drafts[0].Stale(state.headSHA) || !drafts[1].Stale(state.headSHA) {
		t.Fatalf("drafts after the head moved: %+v, want both stale", drafts)
	}
	if err := moved.SaveDraft(ctx, domain.ReviewDraft{ID: "2", Comment: domain.DraftComment{Body: "keep the 2"}}); err != nil {
		t.Fatal(err)
	}
	count, err := moved.Submit(ctx, domain.VerdictRequestChanges, "")
	if err != nil || count != 1 {
		t.Fatalf("Submit() = %d, %v", count, err)
	}
	wantPosted := []map[string]any{{
		"event": "REQUEST_CHANGES", "body": "1 comment on the diff.", "commit_id": state.headSHA,
		"comments": []any{map[string]any{"path": "a.txt", "body": "keep the 2", "old_position": float64(2)}},
	}}
	if !reflect.DeepEqual(state.posted, wantPosted) {
		t.Errorf("posted %#v\nwant %#v", state.posted, wantPosted)
	}
	if drafts, _ := moved.Drafts(ctx); len(drafts) != 1 || drafts[0].ID != "1" {
		t.Errorf("drafts after submitting: %+v, want the stale one kept", drafts)
	}
}

func TestReviewWarnsWhenHeadIsNotTheMergeRequests(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	state := &forgejoState{}
	server := fakeForgejo(t, state)
	root := branchOnForge(t, server.URL+"/owner/repo.git")
	pushed := revParse(t, root, "HEAD")
	commitFiles(t, root, "drei", map[string]string{"a.txt": "1\nzwei\ndrei\n"})
	host := strings.TrimPrefix(server.URL, "http://")
	writeForgesConfig(t, `{"forges": [{"host": "`+host+`", "type": "forgejo", "url": "`+server.URL+`", "token": "secret"}]}`)

	cases := []struct {
		name     string
		headSHA  string
		want     domain.HeadRelation
		unpushed int
	}{
		{"unpushed commit", pushed, domain.HeadAhead, 1},
		{"never fetched", strings.Repeat("ab", 20), domain.HeadNotFetched, 0},
	}
	for _, testCase := range cases {
		state.headSHA = testCase.headSHA
		review, err := newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		comparison := review.HeadComparison()
		if comparison.Relation != testCase.want || len(comparison.Unpushed) != testCase.unpushed {
			t.Errorf("%s: comparison %+v", testCase.name, comparison)
		}
		if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.txt", Line: 3}}); !errors.Is(err, domain.ErrHeadMismatch) {
			t.Errorf("%s: SaveDraft() = %v", testCase.name, err)
		}
	}

	gitCommand(t, root, "reset", "-q", "--hard", "HEAD~2")
	commitFiles(t, root, "elsewhere", map[string]string{"b.txt": "b\n"})
	state.headSHA = pushed
	review, err := newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if comparison := review.HeadComparison(); comparison.Relation != domain.HeadDiverged || len(comparison.Unpushed) != 1 {
		t.Errorf("diverged: %+v", comparison)
	}
	gitCommand(t, root, "reset", "-q", "--hard", "HEAD~1")
	review, err = newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if comparison := review.HeadComparison(); comparison.Relation != domain.HeadBehind || comparison.Behind != 1 {
		t.Errorf("behind: %+v", comparison)
	}
}

// detachedOnForge is branchOnForge's repo with origin/feat/x fetched at its
// HEAD, then detached there, as meeseeks leaves a worktree.
func detachedOnForge(t *testing.T, remoteURL string) string {
	root := branchOnForge(t, remoteURL)
	gitCommand(t, root, "update-ref", "refs/remotes/origin/feat/x", "HEAD")
	gitCommand(t, root, "checkout", "-q", "--detach")
	return root
}

func pullFrom(number int, branch, headSHA string) map[string]any {
	return map[string]any{
		"number": number, "title": "From " + branch, "state": "open", "user": map[string]any{"login": "carol"},
		"head": map[string]any{"ref": branch, "sha": headSHA, "repo_id": 1},
		"base": map[string]any{"ref": "main", "sha": "start", "repo_id": 1, "repo": map[string]any{"full_name": "owner/repo"}},
	}
}

func TestReviewFindsTheMergeRequestOfADetachedHead(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	state := &forgejoState{}
	server := fakeForgejo(t, state)
	root := detachedOnForge(t, server.URL+"/owner/repo.git")
	state.headSHA = revParse(t, root, "HEAD")
	host := strings.TrimPrefix(server.URL, "http://")
	writeForgesConfig(t, `{"forges": [{"host": "`+host+`", "type": "forgejo", "url": "`+server.URL+`", "token": "secret"}]}`)
	layout := layoutAt(t, root)

	review, err := newReview(layout).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if review.History().Repo.Branch != "" {
		t.Fatalf("repo %+v is not detached", review.History().Repo)
	}
	mergeRequest, err := review.MergeRequest()
	if err != nil || mergeRequest.Number != 12 || review.HeadComparison().Relation != domain.HeadPushed {
		t.Fatalf("MergeRequest() = %+v, %v; comparison %+v", mergeRequest, err, review.HeadComparison())
	}
	if history := review.History(); history.Target != "origin/release" || len(history.Commits) != 1 {
		t.Errorf("history %+v: want the merge request's target", history)
	}
	if err := review.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.txt", Side: domain.SideNew, Line: 2, Body: "why?"}}); err != nil {
		t.Errorf("SaveDraft() at the MR head: %v", err)
	}

	gitCommand(t, root, "update-ref", "refs/remotes/origin/feat/y", "HEAD")
	state.morePulls = []map[string]any{pullFrom(13, "feat/y", state.headSHA), pullFrom(14, "elsewhere", "0123abcd")}
	review, err = newReview(layout).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrMergeRequestNotChosen) {
		t.Fatalf("two MRs at HEAD: MergeRequest() err = %v", err)
	}
	if history := review.History(); history.Target != "origin/main" {
		t.Errorf("unchosen: target %s, want the default branch", history.Target)
	}
	candidates := review.MergeRequestCandidates()
	if len(candidates) != 2 || candidates[0].MergeRequest.Number != 12 || candidates[1].MergeRequest.Number != 13 || candidates[1].Comparison.Relation != domain.HeadPushed {
		t.Fatalf("candidates %+v", candidates)
	}
	chosen, err := review.ChooseMergeRequest(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if mergeRequest, err := chosen.MergeRequest(); err != nil || mergeRequest.Number != 13 || chosen.History().Target != "origin/main" {
		t.Errorf("chosen %+v, %v, target %s", mergeRequest, err, chosen.History().Target)
	}
}

func TestReviewOfADetachedHeadWithoutItsMergeRequest(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	state := &forgejoState{headSHA: strings.Repeat("ab", 20)}
	server := fakeForgejo(t, state)
	root := branchOnForge(t, server.URL+"/owner/repo.git")
	gitCommand(t, root, "checkout", "-q", "--detach")
	host := strings.TrimPrefix(server.URL, "http://")
	writeForgesConfig(t, `{"forges": [{"host": "`+host+`", "type": "forgejo", "url": "`+server.URL+`", "token": "secret"}]}`)

	review, err := newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrNoMergeRequest) {
		t.Errorf("squashed MR: MergeRequest() err = %v, want ErrNoMergeRequest", err)
	}
	if history := review.History(); history.Target != "origin/main" || len(history.Commits) != 1 {
		t.Errorf("history %+v: want the default branch", history)
	}
}

// gitState fingerprints everything git keeps for the repo: every file in
// its git dir with its content and, outside objects/, its mtime. When the
// snapshot store writes an object the repo has, git finds it through the
// alternates and freshens its mtime, so gc keeps it a while longer.
func gitState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := map[string]string{}
	gitDir := filepath.Join(root, ".git")
	err := filepath.WalkDir(gitDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative := strings.TrimPrefix(path, gitDir)
		fingerprint := string(content)
		if !strings.HasPrefix(relative, string(filepath.Separator)+"objects"+string(filepath.Separator)) {
			fingerprint = info.ModTime().String() + " " + fingerprint
		}
		state[relative] = fingerprint
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestReviewLeavesTheReposGitStateAlone(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	state := &forgejoState{}
	server := fakeForgejo(t, state)
	root := detachedOnForge(t, server.URL+"/owner/repo.git")
	state.headSHA = revParse(t, root, "HEAD")
	gitCommand(t, root, "update-ref", "refs/remotes/origin/feat/y", "HEAD")
	state.morePulls = []map[string]any{pullFrom(13, "feat/y", state.headSHA)}
	host := strings.TrimPrefix(server.URL, "http://")
	writeForgesConfig(t, `{"forges": [{"host": "`+host+`", "type": "forgejo", "url": "`+server.URL+`", "token": "secret"}]}`)
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("u\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := gitState(t, root)

	review, err := newReview(layoutAt(t, root)).Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	chosen, err := review.ChooseMergeRequest(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chosen.Threads(ctx); err != nil {
		t.Fatal(err)
	}
	for _, commit := range []string{"", chosen.History().Head} {
		if _, err := chosen.RenderDiff(ctx, commit); err != nil {
			t.Fatal(err)
		}
		if _, err := chosen.Diff(ctx, commit); err != nil {
			t.Fatal(err)
		}
	}
	if err := chosen.SaveDraft(ctx, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.txt", Line: 2, Body: "b"}}); err != nil {
		t.Fatal(err)
	}

	after := gitState(t, root)
	for path, fingerprint := range after {
		if before[path] != fingerprint {
			t.Errorf("the review changed .git%s", path)
		}
	}
	for path := range before {
		if _, kept := after[path]; !kept {
			t.Errorf("the review removed .git%s", path)
		}
	}
}
