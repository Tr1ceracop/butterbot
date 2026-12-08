// Package forges holds the use case of configuring the forges merge
// requests are looked up on and testing their tokens.
package forges

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type Dependencies struct {
	Config    port.ForgeConfigStore
	Checker   port.ForgeAccessChecker
	Workspace port.WorkspaceSource
	Remotes   port.RepoRemoteSource
}

type Service struct {
	dependencies Dependencies
}

var _ port.ForgeSettings = (*Service)(nil)

func New(dependencies Dependencies) *Service {
	return &Service{dependencies: dependencies}
}

func (service *Service) List(ctx context.Context) (domain.ForgeList, error) {
	config := service.dependencies.Config
	list := domain.ForgeList{Location: config.Location()}
	entries, err := config.Load()
	if err != nil {
		return list, err
	}
	for _, entry := range entries {
		listing := domain.ForgeListing{Entry: entry}
		if entry.TokenSource == domain.TokenFromEnv {
			listing.TokenVariable = config.TokenVariable(entry.Type)
		}
		list.Forges = append(list.Forges, listing)
	}
	return list, nil
}

func (service *Service) Put(ctx context.Context, replacing string, entry domain.ForgeEntry) error {
	entry.Host = strings.TrimSpace(entry.Host)
	entry.URL = strings.TrimSpace(entry.URL)
	if entry.TokenSource == domain.TokenFromCommand {
		entry.TokenValue = strings.TrimSpace(entry.TokenValue)
	}
	entries, err := service.dependencies.Config.Load()
	if err != nil {
		return err
	}
	if replacing == "" {
		entries = append(entries, entry)
	} else {
		position := indexOfHost(entries, replacing)
		if position < 0 {
			return fmt.Errorf("%w: %s", domain.ErrNoSuchForge, replacing)
		}
		entries[position] = entry
	}
	if err := domain.ValidateForges(entries); err != nil {
		return err
	}
	return service.dependencies.Config.Save(entries)
}

func (service *Service) Delete(ctx context.Context, host string) error {
	entries, err := service.dependencies.Config.Load()
	if err != nil {
		return err
	}
	position := indexOfHost(entries, host)
	if position < 0 {
		return fmt.Errorf("%w: %s", domain.ErrNoSuchForge, host)
	}
	return service.dependencies.Config.Save(slices.Delete(entries, position, position+1))
}

func (service *Service) Suggest(ctx context.Context) (domain.ForgeEntry, bool) {
	entries, err := service.dependencies.Config.Load()
	if err != nil {
		return domain.ForgeEntry{}, false
	}
	for _, remote := range service.remotes(ctx) {
		if indexOfHost(entries, remote.Host) < 0 {
			return domain.ForgeEntry{Host: remote.Host, Type: guessForgeType(remote.Host), TokenSource: domain.TokenFromEnv}, true
		}
	}
	return domain.ForgeEntry{}, false
}

func (service *Service) Check(ctx context.Context, host string) (domain.ForgeAccess, error) {
	entries, err := service.dependencies.Config.Load()
	if err != nil {
		return domain.ForgeAccess{}, err
	}
	position := indexOfHost(entries, host)
	if position < 0 {
		return domain.ForgeAccess{}, fmt.Errorf("%w: %s", domain.ErrNoSuchForge, host)
	}
	entry := entries[position]
	var onHost *domain.RepoRemote
	for _, remote := range service.remotes(ctx) {
		if entry.SameHost(remote.Host) {
			onHost = &remote
			break
		}
	}
	return service.dependencies.Checker.Check(ctx, entry, onHost), nil
}

// remotes are the workspace repos' forge remotes; repos without one are
// left out.
func (service *Service) remotes(ctx context.Context) []domain.RepoRemote {
	workspace, err := service.dependencies.Workspace.Workspace(ctx)
	if err != nil {
		return nil
	}
	var remotes []domain.RepoRemote
	for _, repo := range workspace.Repos {
		if remote, err := service.dependencies.Remotes.Remote(ctx, repo); err == nil {
			remotes = append(remotes, remote)
		}
	}
	return remotes
}

func indexOfHost(entries []domain.ForgeEntry, host string) int {
	return slices.IndexFunc(entries, func(entry domain.ForgeEntry) bool { return entry.SameHost(host) })
}

// guessForgeType reads the type off well-known host names only; any other
// is left to the user, as asking the host would send it a request.
func guessForgeType(host string) domain.ForgeType {
	name := strings.ToLower(host)
	switch {
	case strings.Contains(name, "gitlab"):
		return domain.ForgeGitLab
	case strings.Contains(name, "forgejo"), strings.Contains(name, "gitea"), strings.Contains(name, "codeberg"):
		return domain.ForgeForgejo
	}
	return ""
}
