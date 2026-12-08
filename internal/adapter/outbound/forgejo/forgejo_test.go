package forgejo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

// fakeForgejo serves pull requests by "owner/repo", one page each, and
// fails the test on requests it has no answer for.
type fakeForgejo struct {
	t            *testing.T
	server       *httptest.Server
	pullPages    map[string][][]forgejoapi.PullRequest
	repositories map[string]forgejoapi.Repository
	reviews      []forgejoapi.PullReview
	comments     map[int64][]forgejoapi.PullReviewComment
	// issueComments is pull request 7's conversation.
	issueComments []forgejoapi.IssueComment
	// files by "ref:path"
	files    map[string]string
	requests atomic.Int32
	// posted are the reviews posted, in order.
	posted []forgejoapi.CreatePullReviewOptions
	// refusal answers a posted review with 422 and this message.
	refusal string
	// marked are the conversations resolved or unresolved, as
	// "comments/{id}/resolve"; markStatus, when set, answers them instead.
	marked     []string
	markStatus int
}

func newFakeForgejo(t *testing.T) *fakeForgejo {
	fake := &fakeForgejo{
		t:            t,
		pullPages:    map[string][][]forgejoapi.PullRequest{},
		repositories: map[string]forgejoapi.Repository{},
		comments:     map[int64][]forgejoapi.PullReviewComment{},
		files:        map[string]string{},
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)
	return fake
}

func (fake *fakeForgejo) host() string {
	parsed, _ := url.Parse(fake.server.URL)
	return parsed.Host
}

// config knows the fake as its host, with token.
func (fake *fakeForgejo) config(token string) Config {
	return Config{Hosts: []Host{{Name: fake.host(), BaseURL: fake.server.URL, Token: staticToken(token)}}}
}

func staticToken(token string) TokenFunc {
	return func(context.Context) (string, error) { return token, nil }
}

func (fake *fakeForgejo) serve(writer http.ResponseWriter, request *http.Request) {
	fake.requests.Add(1)
	path := strings.TrimPrefix(request.URL.EscapedPath(), "/api/v1")
	if request.Header.Get("Authorization") != "token secret" {
		writer.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(writer, `{"message":"token is required"}`)
		return
	}
	segments := strings.Split(strings.TrimPrefix(path, "/repos/"), "/")
	if len(segments) < 2 {
		fake.t.Errorf("unexpected request %s %s", request.Method, request.URL)
		http.NotFound(writer, request)
		return
	}
	fullName, rest := segments[0]+"/"+segments[1], strings.Join(segments[2:], "/")
	switch {
	case rest == "":
		repository, known := fake.repositories[fullName]
		if !known {
			http.NotFound(writer, request)
			return
		}
		writeJSON(writer, repository)
	case rest == "pulls":
		if request.URL.Query().Get("state") != "open" {
			fake.t.Errorf("pulls listed with state %q", request.URL.Query().Get("state"))
		}
		var page int
		fmt.Sscan(request.URL.Query().Get("page"), &page)
		pages := fake.pullPages[fullName]
		if page < 1 || page > len(pages) {
			writeJSON(writer, []forgejoapi.PullRequest{})
			return
		}
		writeJSON(writer, pages[page-1])
	case rest == "pulls/7/reviews" && request.Method == http.MethodGet:
		if request.URL.Query().Get("page") == "1" {
			writeJSON(writer, fake.reviews)
		} else {
			writeJSON(writer, []forgejoapi.PullReview{})
		}
	case rest == "pulls/7/reviews" && request.Method == http.MethodPost:
		var options forgejoapi.CreatePullReviewOptions
		if err := json.NewDecoder(request.Body).Decode(&options); err != nil {
			fake.t.Error(err)
		}
		if fake.refuse(writer) {
			return
		}
		fake.posted = append(fake.posted, options)
		writeJSON(writer, forgejoapi.PullReview{ID: 99, State: options.Event, CommitID: options.CommitID, Body: options.Body})
	case strings.HasPrefix(rest, "pulls/7/reviews/") && strings.HasSuffix(rest, "/comments") && request.Method == http.MethodGet:
		var reviewID int64
		fmt.Sscan(strings.TrimSuffix(strings.TrimPrefix(rest, "pulls/7/reviews/"), "/comments"), &reviewID)
		comments, known := fake.comments[reviewID]
		if !known {
			fake.t.Errorf("comments of review %d requested", reviewID)
		}
		writeJSON(writer, comments)
	case rest == "issues/7/comments" && request.Method == http.MethodGet:
		writeJSON(writer, append([]forgejoapi.IssueComment{}, fake.issueComments...))
	case strings.HasPrefix(rest, "pulls/comments/") && request.Method == http.MethodPost:
		if fake.markStatus != 0 {
			writer.WriteHeader(fake.markStatus)
			writeJSON(writer, map[string]string{"message": http.StatusText(fake.markStatus)})
			return
		}
		fake.marked = append(fake.marked, strings.TrimPrefix(rest, "pulls/"))
		writeJSON(writer, forgejoapi.PullReviewComment{})
	case strings.HasPrefix(rest, "raw/"):
		filePath, _ := url.PathUnescape(strings.TrimPrefix(rest, "raw/"))
		content, known := fake.files[request.URL.Query().Get("ref")+":"+filePath]
		if !known {
			http.NotFound(writer, request)
			return
		}
		fmt.Fprint(writer, content)
	default:
		fake.t.Errorf("unexpected request %s %s", request.Method, request.URL)
		http.NotFound(writer, request)
	}
}

func (fake *fakeForgejo) refuse(writer http.ResponseWriter) bool {
	if fake.refusal == "" {
		return false
	}
	writer.WriteHeader(http.StatusUnprocessableEntity)
	writeJSON(writer, map[string]string{"message": fake.refusal})
	return true
}

func writeJSON(writer http.ResponseWriter, value any) {
	writer.Header().Set("Content-Type", "application/json")
	json.NewEncoder(writer).Encode(value)
}

func pullRequest(number int, headRef string, headRepoID, baseRepoID int64) forgejoapi.PullRequest {
	return forgejoapi.PullRequest{
		Number:    number,
		Title:     fmt.Sprintf("PR %d", number),
		Body:      "description",
		User:      &forgejoapi.User{Login: "author"},
		HTMLURL:   fmt.Sprintf("https://forge.example/owner/repo/pulls/%d", number),
		MergeBase: "merge-base",
		Base:      forgejoapi.BranchInfo{Ref: "develop", SHA: "develop-head", RepoID: baseRepoID, Repo: &forgejoapi.Repository{ID: baseRepoID, FullName: "owner/repo"}},
		Head:      forgejoapi.BranchInfo{Label: headRef, Ref: headRef, SHA: "feature-head", RepoID: headRepoID},
	}
}

func repoWithRemote(t *testing.T, remoteURL string) string {
	t.Helper()
	repoPath := t.TempDir()
	mustGit(t, repoPath, "init", "-q")
	mustGit(t, repoPath, "remote", "add", "origin", remoteURL)
	return repoPath
}

// findOne fails the test unless FindForHead finds exactly one pull request.
func findOne(t *testing.T, forge *Forge, repo domain.WorkspaceRepo) domain.MergeRequest {
	t.Helper()
	mergeRequests, err := forge.FindForHead(context.Background(), repo)
	if err != nil || len(mergeRequests) != 1 {
		t.Fatalf("FindForHead() = %+v, %v; want one", mergeRequests, err)
	}
	return mergeRequests[0]
}

func numbers(mergeRequests []domain.MergeRequest) []int {
	var found []int
	for _, mergeRequest := range mergeRequests {
		found = append(found, mergeRequest.Number)
	}
	return found
}

func TestFindForHeadPagesThroughOpenPullRequests(t *testing.T) {
	fake := newFakeForgejo(t)
	forkPullRequest := pullRequest(5, "feature", 2, 1)
	wanted := pullRequest(7, "feature", 1, 1)
	wanted.Title = "WIP: half done"
	fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{
		{pullRequest(3, "other", 1, 1), forkPullRequest},
		{wanted},
	}
	repo := domain.WorkspaceRepo{Name: "repo", Path: repoWithRemote(t, fake.server.URL+"/owner/repo.git"), Branch: "feature"}

	mergeRequest := findOne(t, New(fake.config("secret")), repo)
	want := domain.MergeRequest{
		Forge: "forgejo", APIBase: fake.server.URL, Project: "owner/repo", Number: 7, Title: "WIP: half done", Description: "description",
		Author: "author", WebURL: "https://forge.example/owner/repo/pulls/7", SourceBranch: "feature", TargetBranch: "develop",
		BaseSHA: "merge-base", StartSHA: "develop-head", HeadSHA: "feature-head", State: "open", Draft: true,
	}
	if mergeRequest != want {
		t.Errorf("merge request = %+v\nwant %+v", mergeRequest, want)
	}
}

func TestFindForHeadFollowsTheUpstreamRemoteAndBranch(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{{pullRequest(7, "remote-name", 1, 1)}}
	repoPath := repoWithRemote(t, "/srv/not-a-forge.git")
	mustGit(t, repoPath, "remote", "add", "upstream", fake.server.URL+"/owner/repo")
	mustGit(t, repoPath, "config", "branch.local-name.remote", "upstream")
	mustGit(t, repoPath, "config", "branch.local-name.merge", "refs/heads/remote-name")

	mergeRequest := findOne(t, New(fake.config("secret")), domain.WorkspaceRepo{Path: repoPath, Branch: "local-name"})
	if mergeRequest.Number != 7 || mergeRequest.SourceBranch != "remote-name" {
		t.Fatalf("FindForHead() = %+v", mergeRequest)
	}
}

func TestFindForHeadLooksInTheForksParent(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.repositories["me/repo"] = forgejoapi.Repository{ID: 2, FullName: "me/repo", Parent: &forgejoapi.Repository{ID: 1, Name: "repo", Owner: &forgejoapi.User{Login: "owner"}}}
	fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{{pullRequest(4, "feature", 1, 1), pullRequest(7, "feature", 2, 1)}}

	repo := domain.WorkspaceRepo{Path: repoWithRemote(t, fake.server.URL+"/me/repo.git"), Branch: "feature"}
	mergeRequest := findOne(t, New(fake.config("secret")), repo)
	if mergeRequest.Number != 7 || mergeRequest.Project != "owner/repo" {
		t.Fatalf("FindForHead() = %+v", mergeRequest)
	}
}

func TestHostAliasIsReachedAtItsBaseURL(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{{pullRequest(7, "feature", 1, 1)}}
	forge := New(Config{Hosts: []Host{{Name: "forge-alias", BaseURL: fake.server.URL + "/", Token: staticToken("secret")}}})

	repo := domain.WorkspaceRepo{Path: repoWithRemote(t, "git@forge-alias:owner/repo.git"), Branch: "feature"}
	if mergeRequest := findOne(t, forge, repo); mergeRequest.APIBase != fake.server.URL {
		t.Fatalf("FindForHead() = %+v", mergeRequest)
	}
}

// commitOn commits an empty change to repoPath's HEAD and returns its SHA.
func commitOn(t *testing.T, repoPath, message string) string {
	t.Helper()
	mustGit(t, repoPath, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-q", "--allow-empty", "-m", message)
	sha, err := gitexec.Run(context.Background(), repoPath, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func atHead(pullRequest forgejoapi.PullRequest, sha string) forgejoapi.PullRequest {
	pullRequest.Head.SHA = sha
	return pullRequest
}

func TestFindForHeadOnADetachedHead(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.repositories["owner/repo"] = forgejoapi.Repository{ID: 1, FullName: "owner/repo"}
	repoPath := repoWithRemote(t, fake.server.URL+"/owner/repo.git")
	base := commitOn(t, repoPath, "base")
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/develop", base)
	head := commitOn(t, repoPath, "work")
	pushed := commitOn(t, repoPath, "more work")
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/ahead", pushed)
	mustGit(t, repoPath, "checkout", "-q", "--detach", head)
	detached := domain.WorkspaceRepo{Name: "repo", Path: repoPath}
	forge := New(fake.config("secret"))

	cases := []struct {
		name  string
		refs  map[string]string
		pulls []forgejoapi.PullRequest
		want  []int
	}{
		{"one remote branch at HEAD", map[string]string{"at-head": head},
			[]forgejoapi.PullRequest{atHead(pullRequest(7, "at-head", 1, 1), head), pullRequest(8, "unrelated", 1, 1)}, []int{7}},
		{"two remote branches at HEAD", map[string]string{"at-head": head, "copy": head},
			[]forgejoapi.PullRequest{atHead(pullRequest(7, "at-head", 1, 1), head), atHead(pullRequest(9, "copy", 1, 1), head)}, []int{7, 9}},
		{"HEAD behind a remote branch", nil,
			[]forgejoapi.PullRequest{atHead(pullRequest(4, "ahead", 1, 1), pushed)}, []int{4}},
		{"head SHA from a fork, branch never fetched", nil,
			[]forgejoapi.PullRequest{atHead(pullRequest(6, "fork-branch", 2, 1), head)}, []int{6}},
		{"squashed: no branch has HEAD", map[string]string{"squashed": base},
			[]forgejoapi.PullRequest{atHead(pullRequest(5, "squashed", 1, 1), base)}, nil},
	}
	for _, testCase := range cases {
		for name, sha := range testCase.refs {
			mustGit(t, repoPath, "update-ref", "refs/remotes/origin/"+name, sha)
		}
		fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{testCase.pulls}
		mergeRequests, err := forge.FindForHead(context.Background(), detached)
		if err != nil || !reflect.DeepEqual(numbers(mergeRequests), testCase.want) {
			t.Errorf("%s: FindForHead() = %v, %v; want %v", testCase.name, numbers(mergeRequests), err, testCase.want)
		}
		for name := range testCase.refs {
			mustGit(t, repoPath, "update-ref", "-d", "refs/remotes/origin/"+name)
		}
	}
}

func TestFindForHeadSkipsBranchesWhoseTargetHasHead(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.repositories["owner/repo"] = forgejoapi.Repository{ID: 1, FullName: "owner/repo"}
	repoPath := repoWithRemote(t, fake.server.URL+"/owner/repo.git")
	head := commitOn(t, repoPath, "merged long ago")
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/develop", commitOn(t, repoPath, "develop moves on"))
	mustGit(t, repoPath, "update-ref", "refs/remotes/origin/later", commitOn(t, repoPath, "later work"))
	mustGit(t, repoPath, "checkout", "-q", "--detach", head)
	fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{{pullRequest(8, "later", 1, 1)}}

	mergeRequests, err := New(fake.config("secret")).FindForHead(context.Background(), domain.WorkspaceRepo{Path: repoPath})
	if err != nil || len(mergeRequests) != 0 {
		t.Errorf("FindForHead() = %v, %v; want none: develop, the target, has HEAD", numbers(mergeRequests), err)
	}
}

func TestFindForHeadErrors(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.repositories["owner/repo"] = forgejoapi.Repository{ID: 1, FullName: "owner/repo"}
	fake.pullPages["owner/repo"] = [][]forgejoapi.PullRequest{{pullRequest(7, "other", 1, 1)}}
	forgeURL := fake.server.URL + "/owner/repo.git"
	failingToken := Config{Hosts: []Host{{Name: fake.host(), BaseURL: fake.server.URL, Token: func(context.Context) (string, error) {
		return "", errors.New("pass: no such entry")
	}}}}

	cases := []struct {
		name   string
		config Config
		repo   domain.WorkspaceRepo
		want   error
	}{
		{"detached HEAD", fake.config("secret"), domain.WorkspaceRepo{Path: repoWithRemote(t, forgeURL)}, nil},
		{"no open pull request", fake.config("secret"), domain.WorkspaceRepo{Path: repoWithRemote(t, forgeURL), Branch: "feature"}, nil},
		{"no token", fake.config(""), domain.WorkspaceRepo{Path: repoWithRemote(t, forgeURL), Branch: "feature"}, domain.ErrNoForgeToken},
		{"token command fails", failingToken, domain.WorkspaceRepo{Path: repoWithRemote(t, forgeURL), Branch: "feature"}, domain.ErrNoForgeToken},
		{"token rejected", fake.config("invalid"), domain.WorkspaceRepo{Path: repoWithRemote(t, forgeURL), Branch: "feature"}, domain.ErrForgeAuth},
		{"local remote", fake.config("secret"), domain.WorkspaceRepo{Path: repoWithRemote(t, "/srv/git/repo.git"), Branch: "feature"}, domain.ErrUnknownForge},
		{"no remote", fake.config("secret"), domain.WorkspaceRepo{Path: t.TempDir(), Branch: "feature"}, domain.ErrUnknownForge},
	}
	mustGit(t, cases[len(cases)-1].repo.Path, "init", "-q")
	for _, testCase := range cases {
		mergeRequests, err := New(testCase.config).FindForHead(context.Background(), testCase.repo)
		if !errors.Is(err, testCase.want) || len(mergeRequests) != 0 {
			t.Errorf("%s: FindForHead() = %v, %v; want none, %v", testCase.name, numbers(mergeRequests), err, testCase.want)
		}
	}
}

func TestUnconfiguredHostGetsNoRequest(t *testing.T) {
	fake := newFakeForgejo(t)
	forge := New(Config{Hosts: []Host{{Name: "elsewhere.example", Token: staticToken("secret")}}})
	repo := domain.WorkspaceRepo{Path: repoWithRemote(t, fake.server.URL+"/owner/repo.git"), Branch: "feature"}

	_, err := forge.FindForHead(context.Background(), repo)
	var hostError *domain.ForgeHostError
	if !errors.Is(err, domain.ErrUnknownForge) || !errors.As(err, &hostError) || hostError.Host != fake.host() {
		t.Errorf("FindForHead() err = %v, want ErrUnknownForge on %s", err, fake.host())
	}
	if _, err := forge.Threads(context.Background(), mergeRequestOn(fake)); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("Threads() err = %v, want ErrUnknownForge", err)
	}
	if err := forge.PostReview(context.Background(), mergeRequestOn(fake), domain.ForgeReview{Body: "b"}, nil); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("PostReview() err = %v, want ErrUnknownForge", err)
	}
	if requests := fake.requests.Load(); requests != 0 {
		t.Errorf("unconfigured host got %d requests", requests)
	}
}

func mergeRequestOn(fake *fakeForgejo) domain.MergeRequest {
	return domain.MergeRequest{
		Forge: "forgejo", APIBase: fake.server.URL, Project: "owner/repo", Number: 7, WebURL: fake.server.URL + "/owner/repo/pulls/7",
		BaseSHA: "base", StartSHA: "start", HeadSHA: "head",
	}
}

func TestThreads(t *testing.T) {
	fake := newFakeForgejo(t)
	at := func(minute int) time.Time { return time.Date(2026, 11, 1, 10, minute, 0, 0, time.UTC) }
	fake.reviews = []forgejoapi.PullReview{
		{ID: 1, State: forgejoapi.ReviewStateComment, CommitID: "old-head", Stale: true, CommentsCount: 5},
		{ID: 2, State: forgejoapi.ReviewStatePending, CommitID: "head", CommentsCount: 1},
		{ID: 3, State: forgejoapi.ReviewStateRequestReview},
		{ID: 4, State: forgejoapi.ReviewStateRequestChanges, CommitID: "head", CommentsCount: 1},
	}
	fake.comments[1] = []forgejoapi.PullReviewComment{
		{ID: 10, Path: "main.go", Position: 3, CommitID: "blame", User: &forgejoapi.User{Login: "alice"}, Body: "still here", CreatedAt: at(1),
			DiffHunk: "@@ -1,2 +1,3 @@\n package main\n+\n+func main() {}"},
		{ID: 11, Path: "main.go", Position: 2, CommitID: "blame", User: &forgejoapi.User{Login: "alice"}, Body: "changed since", CreatedAt: at(2),
			DiffHunk: "@@ -1,1 +1,2 @@\n package main\n+import \"os\""},
		{ID: 12, Path: "gone.go", OriginalPosition: 2, CommitID: "old-head", User: &forgejoapi.User{Login: "alice"}, Body: "removed line", CreatedAt: at(3),
			DiffHunk: "@@ -1,2 +1,1 @@\n package gone\n-var unused int"},
		{ID: 13, Path: "main.go", User: &forgejoapi.User{Login: "alice"}, Body: "file comment", CreatedAt: at(4)},
		{ID: 14, Path: "nohunk.go", Position: 1, CommitID: "blame", User: &forgejoapi.User{Login: "alice"}, Body: "no hunk", CreatedAt: at(5)},
	}
	fake.comments[4] = []forgejoapi.PullReviewComment{
		{ID: 20, Path: "main.go", Position: 3, CommitID: "blame", User: &forgejoapi.User{Login: "bob"}, Resolver: &forgejoapi.User{Login: "bob"}, Body: "reply", CreatedAt: at(6),
			DiffHunk: "@@ -1,2 +1,3 @@\n package main\n+\n+func main() {}"},
	}
	fake.files["head:main.go"] = "package main\nimport \"fmt\"\nfunc main() {}\n"
	fake.files["base:gone.go"] = "package gone\nvar unused int\n"

	threads, err := New(fake.config("secret")).Threads(context.Background(), mergeRequestOn(fake))
	if err != nil {
		t.Fatal(err)
	}
	type summary struct {
		ID       string
		Path     string
		Side     domain.DiffSide
		Line     int
		Commit   string
		Outdated bool
		Resolved bool
		Bodies   string
	}
	var got []summary
	for _, thread := range threads {
		var bodies []string
		for _, comment := range thread.Comments {
			bodies = append(bodies, comment.Author+": "+comment.Body)
		}
		got = append(got, summary{thread.ID, thread.Path, thread.Side, thread.Line, thread.Commit, thread.Outdated, thread.Resolved, strings.Join(bodies, " | ")})
	}
	want := []summary{
		{"10", "main.go", domain.SideNew, 3, "old-head", false, true, "alice: still here | bob: reply"},
		{"11", "main.go", domain.SideNew, 2, "old-head", true, false, "alice: changed since"},
		{"12", "gone.go", domain.SideOld, 2, "old-head", false, false, "alice: removed line"},
		{"14", "nohunk.go", domain.SideNew, 1, "old-head", true, false, "alice: no hunk"},
	}
	if len(got) != len(want) {
		t.Fatalf("threads = %+v\nwant %+v", got, want)
	}
	for position := range want {
		if got[position] != want[position] {
			t.Errorf("thread %d = %+v\nwant %+v", position, got[position], want[position])
		}
	}
	for _, thread := range threads {
		if thread.NoReplies != thread.Outdated {
			t.Errorf("thread %s: NoReplies %v, want it as Outdated, %v", thread.ID, thread.NoReplies, thread.Outdated)
		}
	}
	if !threads[0].Comments[1].CreatedAt.Equal(at(6)) || threads[0].Comments[1].ID != "20" {
		t.Errorf("reply = %+v", threads[0].Comments[1])
	}
	if threads[1].Hunk != "@@ -1,1 +1,2 @@\n package main\n+import \"os\"" || threads[3].Hunk != "" {
		t.Errorf("hunks %q, %q: each thread keeps its opening comment's", threads[1].Hunk, threads[3].Hunk)
	}
}

func TestGeneralCommentsAreTheConversationAndReviewSummaries(t *testing.T) {
	fake := newFakeForgejo(t)
	at := func(minute int) time.Time { return time.Date(2026, 11, 1, 10, minute, 0, 0, time.UTC) }
	fake.issueComments = []forgejoapi.IssueComment{
		{ID: 30, User: &forgejoapi.User{Login: "alice"}, Body: "first", CreatedAt: at(1)},
		{ID: 31, User: &forgejoapi.User{Login: "carol"}, Body: "later", CreatedAt: at(5)},
	}
	fake.reviews = []forgejoapi.PullReview{
		{ID: 1, State: forgejoapi.ReviewStateApproved, User: &forgejoapi.User{Login: "bob"}, Body: "ship it", SubmittedAt: at(3)},
		{ID: 2, State: forgejoapi.ReviewStateComment, User: &forgejoapi.User{Login: "bob"}, Body: "  ", SubmittedAt: at(4)},
		{ID: 3, State: forgejoapi.ReviewStatePending, User: &forgejoapi.User{Login: "me"}, Body: "pending", SubmittedAt: at(2)},
		{ID: 4, State: forgejoapi.ReviewStateRequestReview, User: &forgejoapi.User{Login: "dave"}, Body: "asked", SubmittedAt: at(2)},
		{ID: 5, State: forgejoapi.ReviewStateRequestChanges, User: &forgejoapi.User{Login: "erin"}, Body: "fix it", SubmittedAt: at(6)},
	}
	general, err := New(fake.config("secret")).GeneralComments(context.Background(), mergeRequestOn(fake))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, comment := range general {
		if len(comment.Comments) != 1 {
			t.Fatalf("comment %s has %d comments", comment.ID, len(comment.Comments))
		}
		first := comment.Comments[0]
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%d", comment.ID, comment.Verdict, first.Author, first.Body, first.CreatedAt.Minute()))
	}
	want := []string{
		"comment 30||alice|first|1",
		"review 1|approved|bob|ship it|3",
		"comment 31||carol|later|5",
		"review 5|requested changes|erin|fix it|6",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("general comments\n%q\nwant\n%q", got, want)
	}
}

func TestThreadOnADeletedFileIsOutdated(t *testing.T) {
	fake := newFakeForgejo(t)
	fake.reviews = []forgejoapi.PullReview{{ID: 1, State: forgejoapi.ReviewStateComment, CommitID: "head", CommentsCount: 1}}
	fake.comments[1] = []forgejoapi.PullReviewComment{
		{ID: 10, Path: "deleted.go", Position: 1, DiffHunk: "@@ -0,0 +1,1 @@\n+package deleted"},
	}
	threads, err := New(fake.config("secret")).Threads(context.Background(), mergeRequestOn(fake))
	if err != nil || len(threads) != 1 || !threads[0].Outdated {
		t.Fatalf("Threads() = %+v, %v", threads, err)
	}
}

func TestHunkLine(t *testing.T) {
	hunk := "@@ -10,4 +10,4 @@ func f() {\n context\n-removed\n+added\n context two\r\n\\ No newline at end of file"
	cases := []struct {
		side     domain.DiffSide
		line     int
		want     string
		wantFind bool
	}{
		{domain.SideOld, 10, "context", true},
		{domain.SideOld, 11, "removed", true},
		{domain.SideNew, 11, "added", true},
		{domain.SideOld, 12, "context two", true},
		{domain.SideNew, 12, "context two", true},
		{domain.SideNew, 13, "", false},
	}
	for _, testCase := range cases {
		got, found := hunkLine(hunk, testCase.side, testCase.line)
		if got != testCase.want || found != testCase.wantFind {
			t.Errorf("hunkLine(side %d, line %d) = %q, %v", testCase.side, testCase.line, got, found)
		}
	}
}
