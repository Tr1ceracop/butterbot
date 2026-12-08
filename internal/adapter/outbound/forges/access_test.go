package forges

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// apiFake answers each "METHOD path" with a status and body, 404 for any
// other, and records what it got.
type apiFake struct {
	server  *httptest.Server
	answers map[string]fakeAnswer

	mutex    sync.Mutex
	requests []fakeRequest
}

type fakeAnswer struct {
	status int
	body   string
}

type fakeRequest struct {
	route string
	token string
	body  string
}

func newAPIFake(t *testing.T, answers map[string]fakeAnswer) *apiFake {
	fake := &apiFake{answers: answers}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		route := request.Method + " " + request.URL.EscapedPath()
		fake.mutex.Lock()
		fake.requests = append(fake.requests, fakeRequest{route: route, token: request.Header.Get("Authorization") + request.Header.Get("PRIVATE-TOKEN"), body: string(body)})
		fake.mutex.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		answer, known := fake.answers[route]
		if !known {
			answer = fakeAnswer{http.StatusNotFound, `{"message": "404 Not Found"}`}
		}
		writer.WriteHeader(answer.status)
		_, _ = io.WriteString(writer, answer.body)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (fake *apiFake) host() string {
	return strings.TrimPrefix(fake.server.URL, "http://")
}

func (fake *apiFake) seen() []fakeRequest {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return append([]fakeRequest(nil), fake.requests...)
}

func checkAgainst(fake *apiFake, forgeType domain.ForgeType, project string) domain.ForgeAccess {
	entry := domain.ForgeEntry{Host: fake.host(), Type: forgeType, URL: fake.server.URL, TokenSource: domain.TokenPlain, TokenValue: "secret"}
	var remote *domain.RepoRemote
	if project != "" {
		remote = &domain.RepoRemote{Host: fake.host(), Project: project}
	}
	return NewChecker(Options{Getenv: func(string) string { return "" }}).Check(context.Background(), entry, remote)
}

const (
	gitlabTokenRoute   = "GET /api/v4/personal_access_tokens/self"
	gitlabProjectRoute = "GET /api/v4/projects/mobile%2Fx%2Fy"
)

func gitlabToken(scopes, expiresAt string) fakeAnswer {
	return fakeAnswer{http.StatusOK, `{"id": 1, "active": true, "revoked": false, "scopes": ` + scopes + `, "expires_at": ` + expiresAt + `}`}
}

func gitlabProject(projectLevel, groupLevel string) fakeAnswer {
	return fakeAnswer{http.StatusOK, `{"id": 7, "path_with_namespace": "mobile/x/y", "permissions": {"project_access": ` + projectLevel + `, "group_access": ` + groupLevel + `}}`}
}

func TestCheckGitLab(t *testing.T) {
	cases := []struct {
		name    string
		answers map[string]fakeAnswer
		project string
		want    domain.ForgeAccess
	}{
		{
			name: "maintainer with api",
			answers: map[string]fakeAnswer{
				gitlabTokenRoute:   gitlabToken(`["api"]`, `"2026-12-31"`),
				gitlabProjectRoute: gitlabProject(`{"access_level": 30}`, `{"access_level": 40}`),
			},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessCanPost, Project: "mobile/x/y", Role: "Maintainer", Scopes: []string{"api"}, ExpiresAt: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)},
		},
		{
			name: "reporter",
			answers: map[string]fakeAnswer{
				gitlabTokenRoute:   gitlabToken(`["api"]`, `null`),
				gitlabProjectRoute: gitlabProject(`{"access_level": 20}`, `null`),
			},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessCanPost, Project: "mobile/x/y", Role: "Reporter", Scopes: []string{"api"}, Detail: "approving may need Developer or more"},
		},
		{
			name: "guest",
			answers: map[string]fakeAnswer{
				gitlabTokenRoute:   gitlabToken(`["api"]`, `null`),
				gitlabProjectRoute: gitlabProject(`null`, `{"access_level": 10}`),
			},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessReadOnly, Project: "mobile/x/y", Role: "Guest", Scopes: []string{"api"}, Detail: "Guest may not comment: Reporter or more can"},
		},
		{
			name: "read_api",
			answers: map[string]fakeAnswer{
				gitlabTokenRoute:   gitlabToken(`["read_api", "read_user"]`, `null`),
				gitlabProjectRoute: gitlabProject(`{"access_level": 40}`, `null`),
			},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessReadOnly, Project: "mobile/x/y", Role: "Maintainer", Scopes: []string{"read_api", "read_user"}, Detail: "token lacks api scope"},
		},
		{
			name:    "no api scope at all",
			answers: map[string]fakeAnswer{gitlabTokenRoute: gitlabToken(`["read_user"]`, `null`)},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessMissingScope, Scopes: []string{"read_user"}, Detail: "token lacks the api or read_api scope"},
		},
		{
			name:    "rejected",
			answers: map[string]fakeAnswer{gitlabTokenRoute: {http.StatusUnauthorized, `{"message": "401 Unauthorized"}`}},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenRejected},
		},
		{
			name:    "revoked",
			answers: map[string]fakeAnswer{gitlabTokenRoute: {http.StatusOK, `{"active": false, "revoked": true, "scopes": ["api"]}`}},
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenRejected, Detail: "the token is revoked or expired"},
		},
		{
			name:    "no repo on the host",
			answers: map[string]fakeAnswer{gitlabTokenRoute: gitlabToken(`["api"]`, `null`)},
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenValid, Scopes: []string{"api"}},
		},
		{
			name:    "project not visible",
			answers: map[string]fakeAnswer{gitlabTokenRoute: gitlabToken(`["api"]`, `null`)},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessNoRepo, Project: "mobile/x/y", Scopes: []string{"api"}, Detail: "no access to mobile/x/y"},
		},
		{
			name: "before GitLab 15.5",
			answers: map[string]fakeAnswer{
				"GET /api/v4/user": {http.StatusOK, `{"username": "felix"}`},
				gitlabProjectRoute: gitlabProject(`{"access_level": 30}`, `null`),
			},
			project: "mobile/x/y",
			want:    domain.ForgeAccess{Outcome: domain.AccessCanPost, Project: "mobile/x/y", Role: "Developer", Detail: "scopes unknown before GitLab 15.5"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := newAPIFake(t, testCase.answers)
			got := checkAgainst(fake, domain.ForgeGitLab, testCase.project)
			if testCase.want.Outcome == domain.AccessTokenValid {
				testCase.want.Detail = "repo rights need a workspace repo on " + fake.host()
			}
			if !reflect.DeepEqual(got, testCase.want) {
				t.Errorf("got  %+v\nwant %+v", got, testCase.want)
			}
			for _, request := range fake.seen() {
				if request.token != "secret" || !strings.HasPrefix(request.route, "GET ") {
					t.Errorf("request %+v", request)
				}
			}
		})
	}
}

const (
	forgejoRepoRoute  = "GET /api/v1/repos/tr1ceracop/butterbot"
	forgejoProbeRoute = "POST /api/v1/repos/tr1ceracop/butterbot/pulls/0/reviews"
)

func TestCheckForgejo(t *testing.T) {
	writer := fakeAnswer{http.StatusOK, `{"full_name": "tr1ceracop/butterbot", "permissions": {"admin": false, "push": true, "pull": true}}`}
	cases := []struct {
		name    string
		answers map[string]fakeAnswer
		project string
		want    domain.ForgeAccess
	}{
		{
			name: "write scope",
			answers: map[string]fakeAnswer{
				forgejoRepoRoute:  writer,
				forgejoProbeRoute: {http.StatusNotFound, `{"message": "pull request does not exist"}`},
			},
			project: "sub/tr1ceracop/butterbot",
			want:    domain.ForgeAccess{Outcome: domain.AccessCanPost, Project: "tr1ceracop/butterbot", Role: "write", Scopes: []string{"write:repository"}},
		},
		{
			name: "read scope only",
			answers: map[string]fakeAnswer{
				forgejoRepoRoute:  writer,
				forgejoProbeRoute: {http.StatusForbidden, `{"message": "token does not have at least one of required scope(s): [write:repository]"}`},
			},
			project: "tr1ceracop/butterbot",
			want:    domain.ForgeAccess{Outcome: domain.AccessReadOnly, Project: "tr1ceracop/butterbot", Role: "write", Detail: "token lacks write:repository"},
		},
		{
			name: "probe rejected",
			answers: map[string]fakeAnswer{
				forgejoRepoRoute:  writer,
				forgejoProbeRoute: {http.StatusUnauthorized, `{"message": "token is required"}`},
			},
			project: "tr1ceracop/butterbot",
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenRejected, Project: "tr1ceracop/butterbot", Role: "write"},
		},
		{
			name:    "rejected",
			answers: map[string]fakeAnswer{forgejoRepoRoute: {http.StatusUnauthorized, `{"message": "user does not exist"}`}},
			project: "tr1ceracop/butterbot",
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenRejected},
		},
		{
			name:    "no read scope",
			answers: map[string]fakeAnswer{forgejoRepoRoute: {http.StatusForbidden, `{"message": "token does not have at least one of required scope(s): [read:repository]"}`}},
			project: "tr1ceracop/butterbot",
			want:    domain.ForgeAccess{Outcome: domain.AccessMissingScope, Detail: "token lacks read:repository"},
		},
		{
			name:    "repo not visible",
			answers: map[string]fakeAnswer{},
			project: "tr1ceracop/butterbot",
			want:    domain.ForgeAccess{Outcome: domain.AccessNoRepo, Project: "tr1ceracop/butterbot", Detail: "no access to tr1ceracop/butterbot"},
		},
		{
			name:    "no repo on the host",
			answers: map[string]fakeAnswer{"GET /api/v1/repos/search": {http.StatusOK, `{"ok": true, "data": []}`}},
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenValid},
		},
		{
			name:    "no repo on the host, rejected",
			answers: map[string]fakeAnswer{"GET /api/v1/repos/search": {http.StatusUnauthorized, `{"message": "invalid token"}`}},
			want:    domain.ForgeAccess{Outcome: domain.AccessTokenRejected},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := newAPIFake(t, testCase.answers)
			got := checkAgainst(fake, domain.ForgeForgejo, testCase.project)
			if testCase.want.Outcome == domain.AccessTokenValid {
				testCase.want.Detail = "repo and write checks need a workspace repo on " + fake.host()
			}
			if !reflect.DeepEqual(got, testCase.want) {
				t.Errorf("got  %+v\nwant %+v", got, testCase.want)
			}
			for _, request := range fake.seen() {
				if request.token != "token secret" {
					t.Errorf("request %+v", request)
				}
				if strings.HasPrefix(request.route, "POST ") && (request.route != forgejoProbeRoute || request.body != `{"event":"COMMENT","body":""}`) {
					t.Errorf("write request %+v", request)
				}
			}
		})
	}
}

func TestCheckWithoutToken(t *testing.T) {
	fake := newAPIFake(t, nil)
	entry := domain.ForgeEntry{Host: fake.host(), Type: domain.ForgeGitLab, URL: fake.server.URL, TokenSource: domain.TokenFromEnv}
	got := NewChecker(Options{Getenv: func(string) string { return "" }}).Check(context.Background(), entry, nil)
	if got.Outcome != domain.AccessNoToken || got.Detail != "set GITLAB_TOKEN or a token source" {
		t.Errorf("got %+v", got)
	}
	if len(fake.seen()) != 0 {
		t.Errorf("requests without a token: %+v", fake.seen())
	}
}

func TestCheckSendsTheTokenToItsOwnHostOnly(t *testing.T) {
	own, other := newAPIFake(t, map[string]fakeAnswer{gitlabTokenRoute: gitlabToken(`["api"]`, `null`)}), newAPIFake(t, nil)
	entry := domain.ForgeEntry{Host: own.host(), Type: domain.ForgeGitLab, URL: own.server.URL, TokenSource: domain.TokenPlain, TokenValue: "secret"}
	elsewhere := &domain.RepoRemote{Host: other.host(), Project: "mobile/x/y"}
	got := NewChecker(Options{}).Check(context.Background(), entry, elsewhere)
	if got.Outcome != domain.AccessTokenValid || len(other.seen()) != 0 {
		t.Errorf("got %+v, other host saw %+v", got, other.seen())
	}
}

func TestParseRemote(t *testing.T) {
	cases := map[string][2]string{
		"git@gitlab.example:mobile/x/y.git":           {"gitlab.example", "mobile/x/y"},
		"ssh://git@git.example:222/owner/repo.git":    {"git.example", "owner/repo"},
		"https://git.example:8443/sub/owner/repo.git": {"git.example:8443", "sub/owner/repo"},
		"work-gitlab:group/repo":                      {"work-gitlab", "group/repo"},
	}
	for remoteURL, want := range cases {
		host, project, err := parseRemote(remoteURL)
		if err != nil || host != want[0] || project != want[1] {
			t.Errorf("%s: %q %q %v", remoteURL, host, project, err)
		}
	}
	for _, remoteURL := range []string{"/srv/repo.git", "./repo", "https://git.example/repo", "file:///srv/owner/repo"} {
		if _, _, err := parseRemote(remoteURL); err == nil {
			t.Errorf("%s parsed", remoteURL)
		}
	}
}
