// Package chat holds the use case of talking to the workspace's agent:
// turns, the snapshots around them and the session's log.
package chat

import (
	"context"
	"errors"
	"io"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type Dependencies struct {
	Workspace     port.WorkspaceSource
	Launcher      port.AgentLauncher
	Snapshots     port.SnapshotStore
	Conversations port.ConversationStore
	DiffRenderer  port.DiffRenderer
	// Files locates edits the agent reports without a patch; nil leaves
	// them unlocated.
	Files port.FileSource
	// AgentDir is where the agent runs; "" is the workspace root.
	AgentDir string
	// Now defaults to time.Now.
	Now func() time.Time
	// CloseGrace is how long Close waits for an interrupted turn to end
	// before it stops the agent anyway; it defaults to 10 seconds.
	CloseGrace time.Duration
	// ExitGrace is how long closing waits for the agent to exit after its
	// input ended before it kills the agent; it defaults to 5 seconds.
	ExitGrace time.Duration
	// TakeGrace is how long a sent message may wait after a turn ended for
	// the agent to take it up before it counts as not delivered; it
	// defaults to 10 seconds.
	TakeGrace time.Duration
}

type Service struct {
	dependencies Dependencies
}

var _ port.Chat = (*Service)(nil)

func New(dependencies Dependencies) *Service {
	if dependencies.Now == nil {
		dependencies.Now = time.Now
	}
	if dependencies.CloseGrace == 0 {
		dependencies.CloseGrace = 10 * time.Second
	}
	if dependencies.ExitGrace == 0 {
		dependencies.ExitGrace = 5 * time.Second
	}
	if dependencies.TakeGrace == 0 {
		dependencies.TakeGrace = 10 * time.Second
	}
	return &Service{dependencies: dependencies}
}

// Open resumes the session options choose, or starts a new one. ctx bounds
// the agent process.
func (service *Service) Open(ctx context.Context, options port.ChatOptions) (port.ChatSession, error) {
	capabilities := service.dependencies.Launcher.Capabilities()
	resumes := options.SessionID != "" || options.Continue
	if resumes && !capabilities.Resume {
		return nil, domain.ErrCannotResume
	}
	workspace, err := service.dependencies.Workspace.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	workspace.AgentDir = service.dependencies.AgentDir
	if workspace.AgentDir == "" {
		workspace.AgentDir = workspace.Root
	}
	if len(workspace.Repos) == 0 {
		warn(options.Warnings, "no git repo in "+workspace.Root+"; turns have no diffs")
	}
	claim := sessionClaim{release: func() error { return nil }}
	switch {
	case options.Continue:
		claim, err = service.claimNewest(workspace)
	case options.SessionID != "":
		claim, err = service.claim(options.SessionID)
	}
	if err != nil {
		return nil, err
	}
	if claim.sessionID != "" {
		if origin := claim.summary.StartedIn(workspace.Root); origin != workspace.AgentDir {
			warn(options.Warnings, "session "+claim.sessionID+" began in "+origin+"; its MCP servers and settings may differ here")
		}
	}
	var history []domain.ChatEntry
	if claim.sessionID != "" {
		if history, err = service.dependencies.Conversations.Load(claim.sessionID); err != nil {
			return nil, errors.Join(err, claim.release())
		}
	}
	agent, err := service.dependencies.Launcher.Launch(ctx, workspace.AgentDir, domain.AgentLaunch{
		ResumeSessionID: claim.sessionID,
		SkipPermissions: options.Yolo,
		SystemPrompt:    domain.SystemPrompt,
		ReviewTools:     capabilities.ReviewTools,
		ExtraArgs:       options.AgentArgs,
	})
	if err != nil {
		return nil, errors.Join(err, claim.release())
	}
	return startSession(service.dependencies, workspace, agent, capabilities, claim, history), nil
}

func (service *Service) Sessions() ([]domain.SessionSummary, error) {
	return service.dependencies.Conversations.Sessions()
}

func warn(warnings io.Writer, text string) {
	if warnings != nil {
		_, _ = io.WriteString(warnings, text+"\n")
	}
}

type sessionClaim struct {
	sessionID string
	summary   domain.SessionSummary
	release   func() error
}

// claimNewest takes the most recently used free session that began where
// the agent runs now.
func (service *Service) claimNewest(workspace domain.Workspace) (sessionClaim, error) {
	sessions, err := service.dependencies.Conversations.Sessions()
	if err != nil {
		return sessionClaim{}, err
	}
	for _, summary := range sessions {
		if summary.StartedIn(workspace.Root) != workspace.AgentDir {
			continue
		}
		release, err := service.dependencies.Conversations.Lock(summary.ID)
		if errors.Is(err, domain.ErrSessionInUse) {
			continue
		}
		if err != nil {
			return sessionClaim{}, err
		}
		return sessionClaim{sessionID: summary.ID, summary: summary, release: release}, nil
	}
	return sessionClaim{}, domain.ErrNoSessionToResume
}

func (service *Service) claim(sessionID string) (sessionClaim, error) {
	sessions, err := service.dependencies.Conversations.Sessions()
	if err != nil {
		return sessionClaim{}, err
	}
	found, err := domain.FindSession(sessions, sessionID)
	if err != nil {
		return sessionClaim{}, err
	}
	release, err := service.dependencies.Conversations.Lock(found.ID)
	if err != nil {
		return sessionClaim{}, err
	}
	return sessionClaim{sessionID: found.ID, summary: found, release: release}, nil
}
