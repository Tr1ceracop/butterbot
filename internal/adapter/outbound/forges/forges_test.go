package forges

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/forgejo"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/gitlab"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// realAdapters wires the Forgejo and GitLab adapters as internal/app does.
var realAdapters = map[domain.ForgeType]NewAdapter{
	domain.ForgeForgejo: func(hosts []Host, httpClient *http.Client) Adapter {
		var forgejoHosts []forgejo.Host
		for _, host := range hosts {
			forgejoHosts = append(forgejoHosts, forgejo.Host{Name: host.Name, BaseURL: host.BaseURL, Token: host.Token})
		}
		return forgejo.New(forgejo.Config{Hosts: forgejoHosts, HTTPClient: httpClient})
	},
	domain.ForgeGitLab: func(hosts []Host, httpClient *http.Client) Adapter {
		var gitlabHosts []gitlab.Host
		for _, host := range hosts {
			gitlabHosts = append(gitlabHosts, gitlab.Host{Name: host.Name, BaseURL: host.BaseURL, Token: host.Token})
		}
		return gitlab.New(gitlab.Options{Hosts: gitlabHosts, HTTPClient: httpClient})
	},
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "forges.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	entries, err := Load(writeConfig(t, `{"forges": [
		{"host": "git.example", "type": "forgejo", "url": "https://git.example/forge", "token_command": "echo t"},
		{"host": "gitlab.example", "type": "gitlab", "token": "t"}]}`))
	if err != nil || len(entries) != 2 || entries[0].URL != "https://git.example/forge" || entries[1].Type != "gitlab" {
		t.Fatalf("Load() = %+v, %v", entries, err)
	}
	if entries, err := Load(filepath.Join(t.TempDir(), "missing.json")); err != nil || entries != nil {
		t.Errorf("missing file: %+v, %v", entries, err)
	}
	invalid := map[string]string{
		"syntax":        `{"forges": [`,
		"unknown field": `{"forges": [{"host": "a", "type": "forgejo", "tokn": "t"}]}`,
		"no host":       `{"forges": [{"type": "forgejo"}]}`,
		"no type":       `{"forges": [{"host": "a"}]}`,
		"unknown type":  `{"forges": [{"host": "a", "type": "github"}]}`,
		"twice":         `{"forges": [{"host": "a", "type": "forgejo"}, {"host": "A", "type": "gitlab"}]}`,
		"both tokens":   `{"forges": [{"host": "a", "type": "forgejo", "token": "t", "token_command": "echo t"}]}`,
		"bad url":       `{"forges": [{"host": "a", "type": "forgejo", "url": "git.example"}]}`,
	}
	for name, content := range invalid {
		if _, err := Load(writeConfig(t, content)); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

func TestTokenSources(t *testing.T) {
	ctx := context.Background()
	environment := map[string]string{"FORGEJO_ACCESS_TOKEN": "access", "GITLAB_TOKEN": "gitlab"}
	getenv := func(name string) string { return environment[name] }
	cases := []struct {
		entry Entry
		want  string
	}{
		{Entry{Type: "forgejo", Token: "own"}, "own"},
		{Entry{Type: "forgejo"}, "access"},
		{Entry{Type: "gitlab"}, "gitlab"},
		{Entry{Type: "forgejo", TokenCommand: "printf ' from-command\\n'"}, "from-command"},
	}
	for _, testCase := range cases {
		source := &tokenSource{entry: testCase.entry, getenv: getenv}
		if token, err := source.Token(ctx); err != nil || token != testCase.want {
			t.Errorf("%+v: %q, %v; want %q", testCase.entry, token, err, testCase.want)
		}
	}
	environment["FORGEJO_TOKEN"] = "preferred"
	if token, _ := (&tokenSource{entry: Entry{Type: "forgejo"}, getenv: getenv}).Token(ctx); token != "preferred" {
		t.Errorf("FORGEJO_TOKEN not preferred: %q", token)
	}
}

func TestTokenCommandRunsOnceAndOnlyWhenNeeded(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	command := fmt.Sprintf("echo run >> %s; echo secret", counter)
	source := &tokenSource{entry: Entry{Type: "forgejo", TokenCommand: command}}
	if _, err := os.Stat(counter); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("command ran before use")
	}
	var group sync.WaitGroup
	for range 3 {
		group.Go(func() {
			if token, err := source.Token(context.Background()); err != nil || token != "secret" {
				t.Errorf("Token() = %q, %v", token, err)
			}
		})
	}
	group.Wait()
	runs, _ := os.ReadFile(counter)
	if strings.Count(string(runs), "run") != 1 {
		t.Errorf("command ran %d times", strings.Count(string(runs), "run"))
	}

	failing := &tokenSource{entry: Entry{Type: "forgejo", TokenCommand: "echo no entry >&2; exit 1"}}
	if _, err := failing.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "no entry") {
		t.Errorf("failing command: %v", err)
	}
}

func TestTokenCommandRunsAgainAfterFailing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "failed-once")
	command := fmt.Sprintf("if [ -e %[1]s ]; then echo secret; else touch %[1]s; echo locked >&2; exit 1; fi", marker)
	source := &tokenSource{entry: Entry{Type: "forgejo", TokenCommand: command}}
	if _, err := source.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("first run: %v, want the failure", err)
	}
	if token, err := source.Token(context.Background()); err != nil || token != "secret" {
		t.Errorf("second run = %q, %v; want the command run again", token, err)
	}
}

// fakeForge counts requests and answers each kind of API with an open
// merge request from "feature".
type fakeForge struct {
	server   *httptest.Server
	mutex    sync.Mutex
	requests []string
}

func newFakeForge(t *testing.T) *fakeForge {
	fake := &fakeForge{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		fake.mutex.Lock()
		fake.requests = append(fake.requests, request.Header.Get("Authorization")+request.Header.Get("PRIVATE-TOKEN")+" "+request.URL.Path)
		fake.mutex.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		path := request.URL.EscapedPath()
		switch {
		case path == "/api/v1/repos/owner/repo/pulls":
			if request.URL.Query().Get("page") != "1" {
				fmt.Fprint(writer, `[]`)
				return
			}
			fmt.Fprint(writer, `[{"number": 3, "state": "open", "head": {"ref": "feature", "repo_id": 1}, "base": {"ref": "main", "repo_id": 1, "repo": {"full_name": "owner/repo"}}}]`)
		case path == "/api/v4/projects/owner%2Frepo/merge_requests":
			fmt.Fprint(writer, `[{"iid": 4, "state": "opened", "source_branch": "feature", "target_branch": "main"}]`)
		case path == "/api/v4/projects/owner%2Frepo/merge_requests/4":
			fmt.Fprint(writer, `{"iid": 4, "state": "opened", "source_branch": "feature", "target_branch": "main",
				"diff_refs": {"base_sha": "base", "start_sha": "start", "head_sha": "head"}}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (fake *fakeForge) host() string {
	return strings.TrimPrefix(fake.server.URL, "http://")
}

func (fake *fakeForge) seen() []string {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return append([]string(nil), fake.requests...)
}

func repoWithRemote(t *testing.T, remoteURL string) domain.WorkspaceRepo {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "feature"}, {"remote", "add", "origin", remoteURL}} {
		if output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	return domain.WorkspaceRepo{Name: "repo", Path: dir, Branch: "feature"}
}

func TestFindForHeadDispatchesByHost(t *testing.T) {
	forgejoFake, gitlabFake := newFakeForge(t), newFakeForge(t)
	forges := New([]Entry{
		{Host: forgejoFake.host(), Type: "forgejo", URL: forgejoFake.server.URL, Token: "forgejo-token"},
		{Host: "gitlab-alias", Type: "gitlab", URL: gitlabFake.server.URL, Token: "gitlab-token"},
	}, Options{Getenv: func(string) string { return "" }, Adapters: realAdapters})
	ctx := context.Background()

	onForgejo, err := forges.FindForHead(ctx, repoWithRemote(t, forgejoFake.server.URL+"/owner/repo.git"))
	if err != nil || len(onForgejo) != 1 || onForgejo[0].Forge != "forgejo" || onForgejo[0].Number != 3 || onForgejo[0].APIBase != forgejoFake.server.URL {
		t.Errorf("forgejo: %+v, %v", onForgejo, err)
	}
	onGitLab, err := forges.FindForHead(ctx, repoWithRemote(t, "git@gitlab-alias:owner/repo.git"))
	if err != nil || len(onGitLab) != 1 || onGitLab[0].Forge != "gitlab" || onGitLab[0].Number != 4 || onGitLab[0].APIBase != gitlabFake.server.URL {
		t.Errorf("gitlab: %+v, %v", onGitLab, err)
	}
	for _, request := range forgejoFake.seen() {
		if !strings.HasPrefix(request, "token forgejo-token ") {
			t.Errorf("forgejo got %q", request)
		}
	}
	for _, request := range gitlabFake.seen() {
		if !strings.HasPrefix(request, "gitlab-token ") {
			t.Errorf("gitlab got %q", request)
		}
	}
}

func TestUnlistedHostGetsNoRequestAndNoToken(t *testing.T) {
	unlisted := newFakeForge(t)
	forges := New([]Entry{{Host: "git.example", Type: "forgejo", Token: "secret"}}, Options{
		Adapters: realAdapters,
		Getenv:   func(string) string { return "env-secret" },
	})
	_, err := forges.FindForHead(context.Background(), repoWithRemote(t, unlisted.server.URL+"/owner/repo.git"))
	var hostError *domain.ForgeHostError
	if !errors.Is(err, domain.ErrUnknownForge) || !errors.As(err, &hostError) || hostError.Host != unlisted.host() {
		t.Errorf("err = %v, want ErrUnknownForge on %s", err, unlisted.host())
	}
	stray := domain.MergeRequest{Forge: "forgejo", APIBase: unlisted.server.URL, Project: "owner/repo", Number: 3}
	if _, err := forges.Threads(context.Background(), stray); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("Threads() err = %v", err)
	}
	if _, err := forges.GeneralComments(context.Background(), stray); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("GeneralComments() err = %v", err)
	}
	if requests := unlisted.seen(); len(requests) != 0 {
		t.Errorf("unlisted host got %v", requests)
	}
}

func TestInvalidConfigFailsEveryLookup(t *testing.T) {
	forges := Open(writeConfig(t, `{"forges": [{"host": "a"}]}`), Options{Adapters: realAdapters})
	_, err := forges.FindForHead(context.Background(), domain.WorkspaceRepo{Branch: "feature"})
	if !errors.Is(err, domain.ErrForgeConfig) || !strings.Contains(err.Error(), "forges.json") {
		t.Errorf("err = %v, want ErrForgeConfig naming the file", err)
	}
}

func TestForgejoDraftsStayLocalGitLabDraftsGoToGitLab(t *testing.T) {
	forgejoFake, gitlabFake := newFakeForge(t), newFakeForge(t)
	store := &memoryDrafts{}
	forges := New([]Entry{
		{Host: forgejoFake.host(), Type: "forgejo", URL: forgejoFake.server.URL, Token: "forgejo-token"},
		{Host: "gitlab-alias", Type: "gitlab", URL: gitlabFake.server.URL, Token: "gitlab-token"},
	}, Options{Getenv: func(string) string { return "" }, Drafts: store, Adapters: realAdapters})
	ctx := context.Background()

	onForgejo := domain.MergeRequest{Forge: "forgejo", APIBase: forgejoFake.server.URL, Project: "owner/repo", Number: 3, HeadSHA: "head"}
	draft, err := forges.CreateDraft(ctx, onForgejo, domain.DraftComment{Path: "a.go", Line: 1, Body: "local"})
	if err != nil || draft.HeadSHA != "head" {
		t.Fatalf("CreateDraft() on Forgejo = %+v, %v", draft, err)
	}
	if drafts, err := forges.Drafts(ctx, onForgejo); err != nil || len(drafts) != 1 {
		t.Errorf("Drafts() on Forgejo = %+v, %v", drafts, err)
	}
	if err := forges.UpdateDraft(ctx, onForgejo, draft.ID, "edited"); err != nil {
		t.Error(err)
	}
	if err := forges.DeleteDraft(ctx, onForgejo, draft.ID); err != nil || len(store.drafts) != 0 {
		t.Errorf("DeleteDraft() on Forgejo = %v, left %+v", err, store.drafts)
	}
	if requests := forgejoFake.seen(); len(requests) != 0 {
		t.Errorf("Forgejo drafts reached Forgejo: %v", requests)
	}

	onGitLab := domain.MergeRequest{Forge: "gitlab", APIBase: gitlabFake.server.URL, Project: "owner/repo", Number: 4, HeadSHA: "head"}
	forges.Drafts(ctx, onGitLab)
	requests := gitlabFake.seen()
	if len(requests) == 0 || !strings.HasSuffix(requests[len(requests)-1], "/merge_requests/4/draft_notes") || len(store.drafts) != 0 {
		t.Errorf("GitLab drafts: requests %v, stored %+v", requests, store.drafts)
	}

	withoutStore := New(nil, Options{Adapters: realAdapters})
	if _, err := withoutStore.Drafts(ctx, onForgejo); err == nil {
		t.Error("Forgejo drafts without a store")
	}
}
