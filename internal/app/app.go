// Package app is the composition root.
package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/inbound/cli"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/claudecode"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/forgejo"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/forges"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/git"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/gitlab"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/localfs"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/localprocess"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/service/ask"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/service/chat"
	forgesettings "git.tr1ceracop.de/gitea_admin/butterbot/internal/core/service/forges"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/service/review"
)

// Version is set at link time: -ldflags "-X git.tr1ceracop.de/gitea_admin/butterbot/internal/app.Version=v1.2.3".
var Version = "(dev)"

// Commit is set at link time where the build has no .git for Go to stamp vcs.revision, as in nix build.
var Commit = ""

// agentTypes are the --agent-type values; the first is the default.
var agentTypes = []string{"claude"}

func Run(ctx context.Context) error {
	command := cli.New(openChat, openReview, openForgeSettings, listSessions, cli.Build{Version: Version, Commit: Commit}, agentTypes)
	command.AddCommand(cli.NewAskCommand(openAsk, agentTypes))
	return command.ExecuteContext(ctx)
}

func openAsk(settings cli.Settings) (port.Ask, error) {
	launcher, err := newLauncher(settings)
	if err != nil {
		return nil, err
	}
	return ask.New(launcher), nil
}

// ExitCode passes on the exit status of a process butterbot ran.
func ExitCode(err error) int {
	if exitError, ok := errors.AsType[*port.ExitError](err); ok {
		return exitError.Code
	}
	return 1
}

func openChat(ctx context.Context, settings cli.Settings) (port.Chat, error) {
	layout, err := locateLayout(ctx, settings)
	if err != nil {
		return nil, err
	}
	launcher, err := newLauncher(settings)
	if err != nil {
		return nil, err
	}
	if err := layout.Ensure(); err != nil {
		return nil, err
	}
	return newChat(layout, launcher), nil
}

// openReview leaves no state behind until a review is opened, so shell
// completion may use it to list the repos.
func openReview(ctx context.Context, settings cli.Settings) (port.Review, error) {
	layout, err := locateLayout(ctx, settings)
	if err != nil {
		return nil, err
	}
	return newReview(layout), nil
}

func listSessions(ctx context.Context, settings cli.Settings) ([]domain.SessionSummary, error) {
	layout, err := locateLayout(ctx, settings)
	if err != nil {
		return nil, err
	}
	return fsstate.NewConversationStore(layout.SessionsDir(), claudecode.DescribeTool).Sessions()
}

func newLauncher(settings cli.Settings) (port.AgentLauncher, error) {
	switch settings.AgentType {
	case "claude":
		return claudecode.NewLauncher(localprocess.Spawner{}, settings.AgentCommand, settings.AgentKillCommand), nil
	}
	return nil, fmt.Errorf("unknown agent type %q", settings.AgentType)
}

func locateLayout(ctx context.Context, settings cli.Settings) (fsstate.Layout, error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return fsstate.Layout{}, err
	}
	home, _ := os.UserHomeDir()
	return fsstate.Locate(ctx, fsstate.LayoutOptions{
		WorkingDir: workingDir,
		Home:       home,
		Dir:        settings.Dir,
		StateDir:   settings.StateDir,
	})
}

func newChat(layout fsstate.Layout, launcher port.AgentLauncher) *chat.Service {
	return chat.New(chat.Dependencies{
		Workspace: git.NewWorkspaceSource(layout.Root),
		Launcher:  launcher,
		Snapshots: git.NewSnapshotStore(layout.SnapshotsDir(), layout.WorkspaceKey()),
		// Logs without tool actions predate the agent port; Claude Code wrote them.
		Conversations: fsstate.NewConversationStore(layout.SessionsDir(), claudecode.DescribeTool),
		DiffRenderer:  git.NewDiffRenderer(layout.SnapshotsDir()),
		Files:         localfs.FileSource{},
		AgentDir:      layout.AgentDir,
	})
}

func newReview(layout fsstate.Layout) *review.Service {
	forgeClients := forges.Open(forgesPath(), forges.Options{HTTPClient: forgeHTTPClient(), Drafts: fsstate.NewReviewDraftStore(layout), Adapters: forgeAdapters})
	return review.New(review.Dependencies{
		Workspace:     git.NewWorkspaceSource(layout.Root),
		History:       git.HistorySource{},
		Snapshots:     git.NewSnapshotStore(layout.SnapshotsDir(), layout.WorkspaceKey()),
		DiffRenderer:  git.NewDiffRenderer(layout.SnapshotsDir()),
		MergeRequests: forgeClients,
		Publisher:     forgeClients,
		Resolver:      forgeClients,
	})
}

// openForgeSettings, like openReview, leaves no state behind.
func openForgeSettings(ctx context.Context, settings cli.Settings) (port.ForgeSettings, error) {
	layout, err := locateLayout(ctx, settings)
	if err != nil {
		return nil, err
	}
	return newForgeSettings(layout), nil
}

func newForgeSettings(layout fsstate.Layout) *forgesettings.Service {
	return forgesettings.New(forgesettings.Dependencies{
		Config:    forges.NewConfigFile(forgesPath(), nil),
		Checker:   forges.NewChecker(forges.Options{HTTPClient: forgeHTTPClient()}),
		Workspace: git.NewWorkspaceSource(layout.Root),
		Remotes:   forges.RemoteSource{},
	})
}

// forgesPath is $XDG_CONFIG_HOME/butterbot/forges.json; without one no
// forge is known. The review reads it anew whenever it changed.
func forgesPath() string {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(configDir, "butterbot", "forges.json")
}

var forgeAdapters = map[domain.ForgeType]forges.NewAdapter{
	domain.ForgeForgejo: func(hosts []forges.Host, httpClient *http.Client) forges.Adapter {
		forgejoHosts := make([]forgejo.Host, 0, len(hosts))
		for _, host := range hosts {
			forgejoHosts = append(forgejoHosts, forgejo.Host{Name: host.Name, BaseURL: host.BaseURL, Token: host.Token})
		}
		return forgejo.New(forgejo.Config{Hosts: forgejoHosts, HTTPClient: httpClient})
	},
	domain.ForgeGitLab: func(hosts []forges.Host, httpClient *http.Client) forges.Adapter {
		gitlabHosts := make([]gitlab.Host, 0, len(hosts))
		for _, host := range hosts {
			gitlabHosts = append(gitlabHosts, gitlab.Host{Name: host.Name, BaseURL: host.BaseURL, Token: host.Token})
		}
		return gitlab.New(gitlab.Options{Hosts: gitlabHosts, HTTPClient: httpClient})
	},
}

func forgeHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}
