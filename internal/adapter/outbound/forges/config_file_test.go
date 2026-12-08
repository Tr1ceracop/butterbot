package forges

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestConfigFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "butterbot", "forges.json")
	file := NewConfigFile(path, func(string) string { return "" })
	if entries, err := file.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("missing file: %+v, %v", entries, err)
	}
	entries := []domain.ForgeEntry{
		{Host: "git.example", Type: domain.ForgeForgejo, URL: "https://git.example/forge", TokenSource: domain.TokenFromCommand, TokenValue: "pass show forgejo"},
		{Host: "work-gitlab", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv},
	}
	if err := file.Save(entries); err != nil {
		t.Fatal(err)
	}
	loaded, err := file.Load()
	if err != nil || !reflect.DeepEqual(loaded, entries) {
		t.Fatalf("Load() = %+v, %v; want %+v", loaded, err, entries)
	}
	content, _ := os.ReadFile(path)
	if !strings.Contains(string(content), `"token_command": "pass show forgejo"`) || strings.Contains(string(content), `"token"`) {
		t.Errorf("file:\n%s", content)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Errorf("mode %v without a plain token", info.Mode().Perm())
	}
	if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o700 {
		t.Errorf("created dir mode %v", info.Mode().Perm())
	}

	entries = append(entries, domain.ForgeEntry{Host: "gitlab.com", Type: domain.ForgeGitLab, TokenSource: domain.TokenPlain, TokenValue: "glpat-secret"})
	if err := file.Save(entries); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v with a plain token", info.Mode().Perm())
	}
	if loaded, _ := file.Load(); !reflect.DeepEqual(loaded, entries) {
		t.Errorf("order or fields lost: %+v", loaded)
	}
	if err := file.Save(entries[:1]); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v: the file's own mode should stay", info.Mode().Perm())
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*"))
	if len(leftovers) != 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}
}

func TestConfigFileRefusesInvalidEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forges.json")
	file := NewConfigFile(path, nil)
	invalid := [][]domain.ForgeEntry{
		{{Host: "", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}},
		{{Host: "a", Type: "github", TokenSource: domain.TokenFromEnv}},
		{{Host: "a", Type: domain.ForgeGitLab, TokenSource: domain.TokenPlain}},
		{{Host: "a", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv, URL: "gitlab.example"}},
		{{Host: "a", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}, {Host: "A", Type: domain.ForgeForgejo, TokenSource: domain.TokenFromEnv}},
	}
	for _, entries := range invalid {
		if err := file.Save(entries); !errors.Is(err, domain.ErrInvalidForge) {
			t.Errorf("Save(%+v) = %v", entries, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("an invalid save wrote the file")
	}
}

func TestConfigFileWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "forges.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{"forges": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "forges.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	file := NewConfigFile(link, nil)
	if err := file.Save([]domain.ForgeEntry{{Host: "a", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v", err)
	}
	if content, _ := os.ReadFile(target); !strings.Contains(string(content), `"host": "a"`) {
		t.Errorf("target:\n%s", content)
	}
}

func TestTokenVariable(t *testing.T) {
	environment := map[string]string{"FORGEJO_ACCESS_TOKEN": "x"}
	file := NewConfigFile("", func(name string) string { return environment[name] })
	if got := file.TokenVariable(domain.ForgeForgejo); got != "FORGEJO_ACCESS_TOKEN" {
		t.Errorf("forgejo: %q", got)
	}
	environment["FORGEJO_TOKEN"] = "y"
	if got := file.TokenVariable(domain.ForgeForgejo); got != "FORGEJO_TOKEN" {
		t.Errorf("forgejo preferring FORGEJO_TOKEN: %q", got)
	}
	if got := file.TokenVariable(domain.ForgeGitLab); got != "" {
		t.Errorf("gitlab: %q", got)
	}
}

func TestOpenedForgesReadTheFileAnewWhenItChanges(t *testing.T) {
	fake := newFakeForge(t)
	path := filepath.Join(t.TempDir(), "forges.json")
	forges := Open(path, Options{Getenv: func(string) string { return "" }, Adapters: realAdapters})
	repo := repoWithRemote(t, fake.server.URL+"/owner/repo.git")
	ctx := context.Background()
	if _, err := forges.FindForHead(ctx, repo); !errors.Is(err, domain.ErrUnknownForge) {
		t.Fatalf("before: %v", err)
	}
	file := NewConfigFile(path, nil)
	added := domain.ForgeEntry{Host: fake.host(), Type: domain.ForgeForgejo, URL: fake.server.URL, TokenSource: domain.TokenPlain, TokenValue: "secret"}
	if err := file.Save([]domain.ForgeEntry{added}); err != nil {
		t.Fatal(err)
	}
	if found, err := forges.FindForHead(ctx, repo); err != nil || len(found) != 1 {
		t.Fatalf("after saving: %+v, %v", found, err)
	}
	if err := os.WriteFile(path, []byte(`{"forges": [{"host": "x"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := forges.FindForHead(ctx, repo); !errors.Is(err, domain.ErrForgeConfig) {
		t.Errorf("after breaking the file: %v", err)
	}
}
