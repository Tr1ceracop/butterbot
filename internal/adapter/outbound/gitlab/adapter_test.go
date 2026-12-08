package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Token  string
	Body   map[string]any
}

// fakeGitLab answers by "METHOD escaped-path" and records every request.
type fakeGitLab struct {
	server  *httptest.Server
	mutex   sync.Mutex
	answers map[string]func(http.ResponseWriter, recordedRequest)
	seen    []recordedRequest
}

func newFakeGitLab(t *testing.T) *fakeGitLab {
	fake := &fakeGitLab{answers: map[string]func(http.ResponseWriter, recordedRequest){}}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		recorded := recordedRequest{
			Method: request.Method,
			Path:   request.URL.EscapedPath(),
			Query:  request.URL.RawQuery,
			Token:  request.Header.Get("PRIVATE-TOKEN"),
		}
		if body, _ := io.ReadAll(request.Body); len(body) > 0 {
			if err := json.Unmarshal(body, &recorded.Body); err != nil {
				t.Errorf("body %s: %v", body, err)
			}
		}
		fake.mutex.Lock()
		fake.seen = append(fake.seen, recorded)
		answer := fake.answers[recorded.Method+" "+recorded.Path]
		fake.mutex.Unlock()
		if answer == nil {
			writer.WriteHeader(http.StatusNotFound)
			fmt.Fprint(writer, `{"message":"404 Not Found"}`)
			return
		}
		answer(writer, recorded)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (fake *fakeGitLab) answer(route string, status int, body string) {
	fake.answers[route] = func(writer http.ResponseWriter, _ recordedRequest) {
		writer.WriteHeader(status)
		fmt.Fprint(writer, body)
	}
}

func (fake *fakeGitLab) requests(method, pathSuffix string) []recordedRequest {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	var matching []recordedRequest
	for _, request := range fake.seen {
		if request.Method == method && strings.HasSuffix(request.Path, pathSuffix) {
			matching = append(matching, request)
		}
	}
	return matching
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func newRepo(t *testing.T, branch string, remotes map[string]string) domain.WorkspaceRepo {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "--quiet", "--initial-branch", branch)
	for name, remoteURL := range remotes {
		runGit(t, dir, "remote", "add", name, remoteURL)
	}
	return domain.WorkspaceRepo{Name: "repo", Path: dir, Branch: branch}
}

const mergeRequestsPath = "/api/v4/projects/group%2Fsub%2Frepo/merge_requests"

func staticToken(token string) TokenFunc {
	return func(context.Context) (string, error) { return token, nil }
}

// options knows the fake as gitlab.example, with token.
func (fake *fakeGitLab) options(token string) Options {
	return Options{Hosts: []Host{{Name: "gitlab.example", BaseURL: fake.server.URL, Token: staticToken(token)}}}
}

func TestFindForHeadReadsTheUpstreamRemoteAndBranch(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath, http.StatusOK, `[{
		"iid": 7, "title": "Add review", "description": "Why", "author": {"username": "alice"},
		"web_url": "https://gitlab.example/group/sub/repo/-/merge_requests/7",
		"source_branch": "feature/review", "target_branch": "main", "sha": "head", "draft": true}]`)
	fake.answer("GET "+mergeRequestsPath+"/7", http.StatusOK, `{
		"iid": 7, "title": "Add review", "description": "Why", "author": {"username": "alice"},
		"web_url": "https://gitlab.example/group/sub/repo/-/merge_requests/7",
		"source_branch": "feature/review", "target_branch": "main", "sha": "head", "draft": true,
		"diff_refs": {"base_sha": "base", "start_sha": "start", "head_sha": "head"}}`)
	repo := newRepo(t, "local-name", map[string]string{
		"origin":   "git@elsewhere.example:other/repo.git",
		"upstream": "git@gitlab.example:group/sub/repo.git",
	})
	runGit(t, repo.Path, "config", "branch.local-name.remote", "upstream")
	runGit(t, repo.Path, "config", "branch.local-name.merge", "refs/heads/feature/review")
	adapter := New(fake.options("host-token"))

	mergeRequests, err := adapter.FindForHead(context.Background(), repo)
	if err != nil || len(mergeRequests) != 1 {
		t.Fatalf("FindForHead() = %+v, %v", mergeRequests, err)
	}
	mergeRequest := mergeRequests[0]
	want := domain.MergeRequest{
		Forge: "gitlab", APIBase: fake.server.URL, Project: "group/sub/repo", Number: 7, Title: "Add review", Description: "Why",
		Author: "alice", WebURL: "https://gitlab.example/group/sub/repo/-/merge_requests/7",
		SourceBranch: "feature/review", TargetBranch: "main",
		BaseSHA: "base", StartSHA: "start", HeadSHA: "head", State: "open", Draft: true,
	}
	if mergeRequest != want {
		t.Errorf("merge request %+v\nwant %+v", mergeRequest, want)
	}
	listed := fake.requests("GET", "/merge_requests")
	if len(listed) != 1 || listed[0].Token != "host-token" || !strings.Contains(listed[0].Query, "source_branch=feature%2Freview") || !strings.Contains(listed[0].Query, "state=opened") {
		t.Errorf("requests %+v", listed)
	}
}

func TestFindForHeadSkipsAForkMergeRequestFromABranchOfTheSameName(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath, http.StatusOK, `[
		{"iid": 3, "source_branch": "main", "target_branch": "main", "sha": "fork-head", "state": "opened", "source_project_id": 99, "target_project_id": 42},
		{"iid": 5, "source_branch": "main", "target_branch": "release", "sha": "own-head", "state": "opened", "source_project_id": 42, "target_project_id": 42}]`)
	fake.answer("GET "+mergeRequestsPath+"/5", http.StatusOK, `{
		"iid": 5, "source_branch": "main", "target_branch": "release", "sha": "own-head", "state": "opened",
		"source_project_id": 42, "target_project_id": 42,
		"diff_refs": {"base_sha": "base", "start_sha": "start", "head_sha": "own-head"}}`)
	repo := newRepo(t, "main", map[string]string{"origin": "git@gitlab.example:group/sub/repo.git"})

	mergeRequests, err := New(fake.options("token")).FindForHead(context.Background(), repo)
	if err != nil || len(mergeRequests) != 1 || mergeRequests[0].Number != 5 {
		t.Fatalf("FindForHead() = %+v, %v; want only the project's own !5", mergeRequests, err)
	}
	if detailed := fake.requests("GET", "/merge_requests/3"); len(detailed) != 0 {
		t.Errorf("read the fork's merge request: %+v", detailed)
	}
}

func TestFindForHeadErrors(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath, http.StatusOK, `[]`)
	options := fake.options("token")
	ctx := context.Background()

	repo := newRepo(t, "feature", map[string]string{"origin": "git@gitlab.example:group/sub/repo.git"})
	if found, err := New(options).FindForHead(ctx, repo); err != nil || len(found) != 0 {
		t.Errorf("no merge request: %+v, %v", found, err)
	}
	detached := repo
	detached.Branch = ""
	if found, err := New(options).FindForHead(ctx, detached); err != nil || len(found) != 0 {
		t.Errorf("detached: %+v, %v", found, err)
	}
	if _, err := New(fake.options("")).FindForHead(ctx, repo); !errors.Is(err, domain.ErrNoForgeToken) {
		t.Errorf("no token: %v", err)
	}
	if _, err := New(options).FindForHead(ctx, newRepo(t, "feature", nil)); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("no remote: %v", err)
	}
	github := newRepo(t, "feature", map[string]string{"origin": "git@github.com:group/repo.git"})
	if _, err := New(options).FindForHead(ctx, github); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("github: %v", err)
	}
}

func TestTokenRejected(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath, http.StatusUnauthorized, `{"message":"401 Unauthorized"}`)
	repo := newRepo(t, "feature", map[string]string{"origin": "git@gitlab.example:group/sub/repo.git"})
	if _, err := New(fake.options("stale")).FindForHead(context.Background(), repo); !errors.Is(err, domain.ErrForgeAuth) {
		t.Errorf("err = %v, want ErrForgeAuth", err)
	}
}

func TestUnconfiguredHostGetsNoRequest(t *testing.T) {
	fake := newFakeGitLab(t)
	adapter := New(Options{Hosts: []Host{{Name: "gitlab.example", Token: staticToken("token")}}})
	ctx := context.Background()
	onOtherHost := newRepo(t, "feature", map[string]string{"origin": fake.server.URL + "/group/sub/repo.git"})

	_, err := adapter.FindForHead(ctx, onOtherHost)
	var hostError *domain.ForgeHostError
	if !errors.Is(err, domain.ErrUnknownForge) || !errors.As(err, &hostError) || hostError.Host != strings.TrimPrefix(fake.server.URL, "http://") {
		t.Errorf("FindForHead() err = %v", err)
	}
	if _, err := adapter.Threads(ctx, testMergeRequest(fake)); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("Threads() err = %v", err)
	}
	if err := adapter.Submit(ctx, testMergeRequest(fake), domain.ForgeReview{Body: "b"}); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("Submit() err = %v", err)
	}
	if len(fake.seen) != 0 {
		t.Errorf("unconfigured host got requests %+v", fake.seen)
	}
}

func commitOn(t *testing.T, repoPath, message string) string {
	t.Helper()
	runGit(t, repoPath, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-q", "--allow-empty", "-m", message)
	output, err := exec.Command("git", "-C", repoPath, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func TestFindForHeadOnADetachedHead(t *testing.T) {
	fake := newFakeGitLab(t)
	repo := newRepo(t, "main", map[string]string{"origin": "git@gitlab.example:group/sub/repo.git"})
	commitOn(t, repo.Path, "base")
	head := commitOn(t, repo.Path, "work")
	pushed := commitOn(t, repo.Path, "more work")
	runGit(t, repo.Path, "update-ref", "refs/remotes/origin/at-head", head)
	runGit(t, repo.Path, "update-ref", "refs/remotes/origin/copy", head)
	runGit(t, repo.Path, "update-ref", "refs/remotes/origin/ahead", pushed)
	runGit(t, repo.Path, "checkout", "-q", "--detach", head)
	repo.Branch = ""
	bySourceBranch := map[string]string{
		"at-head": `[{"iid": 7, "source_branch": "at-head", "target_branch": "main", "sha": "` + head + `", "state": "opened"}]`,
		"copy":    `[{"iid": 9, "source_branch": "copy", "target_branch": "main", "sha": "` + head + `", "state": "opened"}]`,
		"ahead":   `[{"iid": 4, "source_branch": "ahead", "target_branch": "main", "sha": "` + pushed + `", "state": "opened"}]`,
	}
	fake.answers["GET "+mergeRequestsPath] = func(writer http.ResponseWriter, request recordedRequest) {
		query, _ := url.ParseQuery(request.Query)
		answer, known := bySourceBranch[query.Get("source_branch")]
		if !known || query.Get("state") != "opened" {
			answer = `[]`
		}
		fmt.Fprint(writer, answer)
	}
	fake.answer("GET /api/v4/projects/group%2Fsub%2Frepo/repository/commits/"+head+"/merge_requests", http.StatusOK, `[
		{"iid": 7, "source_branch": "at-head", "target_branch": "main", "sha": "`+head+`", "state": "opened"},
		{"iid": 11, "source_branch": "unfetched", "target_branch": "main", "sha": "`+head+`", "state": "opened"},
		{"iid": 12, "source_branch": "moved-on", "target_branch": "main", "sha": "`+pushed+`", "state": "opened"},
		{"iid": 13, "source_branch": "closed", "target_branch": "main", "sha": "`+head+`", "state": "closed"}]`)

	for _, detail := range []struct {
		number int
		branch string
		sha    string
	}{{4, "ahead", pushed}, {7, "at-head", head}, {9, "copy", head}, {11, "unfetched", head}} {
		fake.answer(fmt.Sprintf("GET %s/%d", mergeRequestsPath, detail.number), http.StatusOK, fmt.Sprintf(
			`{"iid": %d, "source_branch": %q, "target_branch": "main", "sha": %q, "state": "opened",
			"diff_refs": {"base_sha": "base", "start_sha": "start", "head_sha": %q}}`, detail.number, detail.branch, detail.sha, detail.sha))
	}

	mergeRequests, err := New(fake.options("token")).FindForHead(context.Background(), repo)
	var numbers []int
	for _, mergeRequest := range mergeRequests {
		numbers = append(numbers, mergeRequest.Number)
	}
	if err != nil || !reflect.DeepEqual(numbers, []int{4, 7, 9, 11}) {
		t.Errorf("FindForHead() = %v, %v; want the branches' 4, 7, 9 and 11 at HEAD", numbers, err)
	}
}

func TestFindForHeadWithoutTheCommitOnTheForge(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath, http.StatusOK, `[]`)
	repo := newRepo(t, "main", map[string]string{"origin": "git@gitlab.example:group/sub/repo.git"})
	commitOn(t, repo.Path, "squashed away")
	repo.Branch = ""
	runGit(t, repo.Path, "checkout", "-q", "--detach")

	mergeRequests, err := New(fake.options("token")).FindForHead(context.Background(), repo)
	if err != nil || len(mergeRequests) != 0 {
		t.Errorf("FindForHead() = %+v, %v; want none for a commit GitLab 404s", mergeRequests, err)
	}
	if asked := fake.requests("GET", "/merge_requests"); len(asked) != 1 || !strings.Contains(asked[0].Path, "/repository/commits/") {
		t.Errorf("requests %+v", asked)
	}
}

func testMergeRequest(fake *fakeGitLab) domain.MergeRequest {
	return domain.MergeRequest{
		Forge: "gitlab", APIBase: fake.server.URL, Project: "group/sub/repo", Number: 7,
		WebURL:  fake.server.URL + "/group/sub/repo/-/merge_requests/7",
		BaseSHA: "base", StartSHA: "start", HeadSHA: "head",
	}
}

func TestThreadsKeepLineDiscussions(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath+"/7/discussions", http.StatusOK, `[
		{"id": "on-new", "notes": [
			{"id": 1, "type": "DiffNote", "body": "why?", "author": {"username": "bob"}, "created_at": "2026-11-20T10:00:00Z",
			 "resolvable": true, "resolved": true,
			 "position": {"position_type": "text", "head_sha": "head", "old_path": "a.go", "new_path": "a.go", "new_line": 12, "old_line": 10}},
			{"id": 2, "type": "DiffNote", "body": "because", "author": {"username": "alice"}, "resolvable": true, "resolved": true},
			{"id": 3, "system": true, "body": "resolved all threads"}]},
		{"id": "on-old", "notes": [
			{"id": 4, "type": "DiffNote", "body": "gone", "author": {"username": "bob"}, "resolvable": true, "resolved": false,
			 "position": {"position_type": "text", "head_sha": "older", "old_path": "b.go", "new_path": "c.go", "old_line": 3,
			  "line_range": {"start": {"line_code": "x_1_1", "type": "old", "old_line": 1}, "end": {"line_code": "x_3_2", "type": "old", "old_line": 3}}}}]},
		{"id": "general", "individual_note": true, "notes": [{"id": 5, "type": null, "body": "LGTM"}]},
		{"id": "image", "notes": [{"id": 6, "type": "DiffNote", "position": {"position_type": "image", "head_sha": "head", "new_path": "logo.png"}}]}
	]`)

	threads, err := New(fake.options("token")).Threads(context.Background(), testMergeRequest(fake))
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 {
		t.Fatalf("threads %+v", threads)
	}
	onNew, onOld := threads[0], threads[1]
	if onNew.ID != "on-new" || onNew.Path != "a.go" || onNew.Side != domain.SideNew || onNew.Line != 12 ||
		onNew.Commit != "head" || onNew.Outdated || !onNew.Resolved || !onNew.Resolvable || len(onNew.Comments) != 2 ||
		onNew.Comments[0].Author != "bob" || onNew.Comments[1].Body != "because" || onNew.Comments[0].CreatedAt.IsZero() {
		t.Errorf("thread on new side %+v", onNew)
	}
	if onNew.StartLine != 0 || onOld.StartLine != 1 {
		t.Errorf("ranges %d, %d; want a single line and 1-3", onNew.StartLine, onOld.StartLine)
	}
	if onOld.Path != "b.go" || onOld.Side != domain.SideOld || onOld.Line != 3 || onOld.Commit != "older" || !onOld.Outdated || onOld.Resolved {
		t.Errorf("thread on old side %+v", onOld)
	}
}

func TestGeneralCommentsKeepDiscussionsNotOnALine(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath+"/7/discussions", http.StatusOK, `[
		{"id": "on-line", "notes": [
			{"id": 1, "type": "DiffNote", "body": "why?", "author": {"username": "bob"}, "created_at": "2026-11-20T10:00:00Z",
			 "position": {"position_type": "text", "head_sha": "head", "new_path": "a.go", "new_line": 12}}]},
		{"id": "pushed", "individual_note": true, "notes": [
			{"id": 2, "type": null, "system": true, "body": "added 1 commit", "created_at": "2026-11-20T09:00:00Z"}]},
		{"id": "thread", "notes": [
			{"id": 3, "type": "DiscussionNote", "body": "plan?", "author": {"username": "carol"}, "created_at": "2026-11-20T12:00:00Z", "resolvable": true, "resolved": true},
			{"id": 4, "type": null, "system": true, "body": "resolved all threads"},
			{"id": 5, "type": "DiscussionNote", "body": "this", "author": {"username": "alice"}, "created_at": "2026-11-20T12:05:00Z", "resolvable": true, "resolved": true}]},
		{"id": "note", "individual_note": true, "notes": [
			{"id": 6, "type": null, "body": "LGTM", "author": {"username": "dave"}, "created_at": "2026-11-20T11:00:00Z"}]}
	]`)

	general, err := New(fake.options("token")).GeneralComments(context.Background(), testMergeRequest(fake))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, comment := range general {
		var bodies []string
		for _, note := range comment.Comments {
			bodies = append(bodies, note.Author+": "+note.Body)
		}
		got = append(got, fmt.Sprintf("%s resolvable %v resolved %v replyable %v %s", comment.ID, comment.Resolvable, comment.Resolved, comment.Replyable, strings.Join(bodies, " | ")))
	}
	want := []string{
		"note resolvable false resolved false replyable true dave: LGTM",
		"thread resolvable true resolved true replyable true carol: plan? | alice: this",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("general comments %q, want %q", got, want)
	}
}
