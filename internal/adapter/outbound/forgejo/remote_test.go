package forgejo

import (
	"context"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

func TestParseRemoteURL(t *testing.T) {
	cases := []struct {
		rawURL string
		want   remoteRepo
	}{
		{"ssh://git@git.example.com:222/owner/repo.git", remoteRepo{Host: "git.example.com", Owner: "owner", Name: "repo"}},
		{"ssh://git@git.example.com/owner/repo", remoteRepo{Host: "git.example.com", Owner: "owner", Name: "repo"}},
		{"git@codeberg.org:owner/repo.git", remoteRepo{Host: "codeberg.org", Owner: "owner", Name: "repo"}},
		{"codeberg.org:/owner/repo.git/", remoteRepo{Host: "codeberg.org", Owner: "owner", Name: "repo"}},
		{"forge-alias:owner/repo", remoteRepo{Host: "forge-alias", Owner: "owner", Name: "repo"}},
		{"https://codeberg.org/owner/repo.git", remoteRepo{Host: "codeberg.org", Owner: "owner", Name: "repo"}},
		{"https://user:secret@codeberg.org/owner/repo", remoteRepo{Host: "codeberg.org", Owner: "owner", Name: "repo"}},
		{"http://localhost:3000/owner/repo.git", remoteRepo{Host: "localhost:3000", Owner: "owner", Name: "repo"}},
		{"https://example.com/forgejo/owner/repo.git", remoteRepo{Host: "example.com", Owner: "owner", Name: "repo"}},
	}
	for _, testCase := range cases {
		got, err := parseRemoteURL(testCase.rawURL)
		if err != nil || got != testCase.want {
			t.Errorf("parseRemoteURL(%q) = %+v, %v; want %+v", testCase.rawURL, got, err, testCase.want)
		}
	}
}

func TestParseRemoteURLRejectsNonForgeRemotes(t *testing.T) {
	for _, rawURL := range []string{
		"/srv/git/repo.git",
		"./repo",
		"file:///srv/git/owner/repo.git",
		"https://codeberg.org/repo",
		"git@codeberg.org:repo.git",
		"",
	} {
		if got, err := parseRemoteURL(rawURL); err == nil {
			t.Errorf("parseRemoteURL(%q) = %+v, want an error", rawURL, got)
		}
	}
}

func mustGit(t *testing.T, repoPath string, args ...string) {
	t.Helper()
	if _, err := gitexec.Run(context.Background(), repoPath, args...); err != nil {
		t.Fatal(err)
	}
}
