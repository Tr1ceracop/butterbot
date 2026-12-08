package forges

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type fakeConfig struct {
	entries   []domain.ForgeEntry
	loadErr   error
	saves     int
	variables map[domain.ForgeType]string
}

func (config *fakeConfig) Location() string { return "/config/forges.json" }

func (config *fakeConfig) Load() ([]domain.ForgeEntry, error) {
	return append([]domain.ForgeEntry(nil), config.entries...), config.loadErr
}

func (config *fakeConfig) Save(entries []domain.ForgeEntry) error {
	config.saves++
	config.entries = entries
	return nil
}

func (config *fakeConfig) TokenVariable(forgeType domain.ForgeType) string {
	return config.variables[forgeType]
}

type fakeChecker struct {
	checked []domain.ForgeEntry
	remotes []*domain.RepoRemote
}

func (checker *fakeChecker) Check(_ context.Context, entry domain.ForgeEntry, remote *domain.RepoRemote) domain.ForgeAccess {
	checker.checked = append(checker.checked, entry)
	checker.remotes = append(checker.remotes, remote)
	return domain.ForgeAccess{Outcome: domain.AccessCanPost}
}

type fakeWorkspace struct {
	port.WorkspaceSource
	repos []domain.WorkspaceRepo
}

func (workspace fakeWorkspace) Workspace(context.Context) (domain.Workspace, error) {
	return domain.Workspace{Repos: workspace.repos}, nil
}

// fakeRemotes maps repo names to their remote's host and project.
type fakeRemotes map[string][2]string

func (remotes fakeRemotes) Remote(_ context.Context, repo domain.WorkspaceRepo) (domain.RepoRemote, error) {
	remote, known := remotes[repo.Name]
	if !known {
		return domain.RepoRemote{}, domain.ErrUnknownForge
	}
	return domain.RepoRemote{Repo: repo, Host: remote[0], Project: remote[1]}, nil
}

func newTestService(config *fakeConfig, checker *fakeChecker, remotes fakeRemotes) *Service {
	return New(Dependencies{
		Config:    config,
		Checker:   checker,
		Workspace: fakeWorkspace{repos: []domain.WorkspaceRepo{{Name: "local"}, {Name: "app"}, {Name: "api"}}},
		Remotes:   remotes,
	})
}

var (
	forgejoEntry = domain.ForgeEntry{Host: "git.example", Type: domain.ForgeForgejo, TokenSource: domain.TokenFromEnv}
	gitlabEntry  = domain.ForgeEntry{Host: "gitlab.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromCommand, TokenValue: "glab config get token"}
)

func TestListNamesTheTokenVariable(t *testing.T) {
	config := &fakeConfig{entries: []domain.ForgeEntry{forgejoEntry, gitlabEntry}, variables: map[domain.ForgeType]string{domain.ForgeForgejo: "FORGEJO_TOKEN", domain.ForgeGitLab: "GITLAB_TOKEN"}}
	list, err := newTestService(config, nil, nil).List(context.Background())
	want := domain.ForgeList{Location: "/config/forges.json", Forges: []domain.ForgeListing{
		{Entry: forgejoEntry, TokenVariable: "FORGEJO_TOKEN"},
		{Entry: gitlabEntry},
	}}
	if err != nil || !reflect.DeepEqual(list, want) {
		t.Errorf("List() = %+v, %v", list, err)
	}

	config.loadErr = errors.New("forges.json: invalid character")
	list, err = newTestService(config, nil, nil).List(context.Background())
	if err == nil || list.Location != "/config/forges.json" {
		t.Errorf("invalid file: %+v, %v", list, err)
	}
}

func TestPutAndDeleteKeepTheOrder(t *testing.T) {
	ctx := context.Background()
	config := &fakeConfig{entries: []domain.ForgeEntry{forgejoEntry, gitlabEntry}}
	service := newTestService(config, nil, nil)

	added := domain.ForgeEntry{Host: " codeberg.org ", Type: domain.ForgeForgejo, TokenSource: domain.TokenPlain, TokenValue: "secret"}
	if err := service.Put(ctx, "", added); err != nil {
		t.Fatal(err)
	}
	edited := gitlabEntry
	edited.Host, edited.URL = "work-gitlab", "https://gitlab.example"
	if err := service.Put(ctx, "GITLAB.example", edited); err != nil {
		t.Fatal(err)
	}
	added.Host = "codeberg.org"
	if want := []domain.ForgeEntry{forgejoEntry, edited, added}; !reflect.DeepEqual(config.entries, want) {
		t.Fatalf("entries %+v", config.entries)
	}
	if err := service.Delete(ctx, "work-gitlab"); err != nil {
		t.Fatal(err)
	}
	if want := []domain.ForgeEntry{forgejoEntry, added}; !reflect.DeepEqual(config.entries, want) {
		t.Errorf("after delete %+v", config.entries)
	}

	saves := config.saves
	if err := service.Put(ctx, "", domain.ForgeEntry{Host: "git.EXAMPLE", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}); !errors.Is(err, domain.ErrInvalidForge) {
		t.Errorf("duplicate host: %v", err)
	}
	if err := service.Put(ctx, "missing", forgejoEntry); !errors.Is(err, domain.ErrNoSuchForge) {
		t.Errorf("replacing a missing host: %v", err)
	}
	if err := service.Delete(ctx, "missing"); !errors.Is(err, domain.ErrNoSuchForge) {
		t.Errorf("deleting a missing host: %v", err)
	}
	config.loadErr = errors.New("broken")
	if err := service.Put(ctx, "", domain.ForgeEntry{Host: "new", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}); err == nil {
		t.Error("saved over an invalid file")
	}
	if config.saves != saves {
		t.Errorf("refused changes saved %d times", config.saves-saves)
	}
}

func TestSuggestTakesTheFirstUnconfiguredRemote(t *testing.T) {
	config := &fakeConfig{entries: []domain.ForgeEntry{forgejoEntry}}
	remotes := fakeRemotes{"app": {"Git.Example", "owner/app"}, "api": {"gitlab.work.example", "group/api"}}
	entry, found := newTestService(config, nil, remotes).Suggest(context.Background())
	want := domain.ForgeEntry{Host: "gitlab.work.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}
	if !found || entry != want {
		t.Errorf("Suggest() = %+v, %v", entry, found)
	}
	remotes["api"] = [2]string{"code.example", "group/api"}
	if entry, _ := newTestService(config, nil, remotes).Suggest(context.Background()); entry.Host != "code.example" || entry.Type != "" {
		t.Errorf("unknown type guessed: %+v", entry)
	}
	config.entries = append(config.entries, domain.ForgeEntry{Host: "code.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv})
	if _, found := newTestService(config, nil, remotes).Suggest(context.Background()); found {
		t.Error("suggested a configured host")
	}
}

func TestCheckPassesTheRepoOnTheHost(t *testing.T) {
	config := &fakeConfig{entries: []domain.ForgeEntry{forgejoEntry, gitlabEntry}}
	checker := &fakeChecker{}
	remotes := fakeRemotes{"app": {"git.example", "owner/app"}}
	service := newTestService(config, checker, remotes)
	ctx := context.Background()
	if access, err := service.Check(ctx, "git.example"); err != nil || access.Outcome != domain.AccessCanPost {
		t.Fatalf("Check() = %+v, %v", access, err)
	}
	if _, err := service.Check(ctx, "gitlab.example"); err != nil {
		t.Fatal(err)
	}
	if checker.remotes[0] == nil || checker.remotes[0].Project != "owner/app" || checker.remotes[1] != nil {
		t.Errorf("remotes %+v", checker.remotes)
	}
	if checker.checked[1] != gitlabEntry {
		t.Errorf("checked %+v", checker.checked)
	}
	if _, err := service.Check(ctx, "missing"); !errors.Is(err, domain.ErrNoSuchForge) {
		t.Errorf("missing host: %v", err)
	}
}
