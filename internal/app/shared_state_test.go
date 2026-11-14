package app

import (
	"context"
	"path/filepath"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type launchRecorder struct {
	launch domain.AgentLaunch
}

func (recorder *launchRecorder) Capabilities() domain.AgentCapabilities {
	return domain.AgentCapabilities{Resume: true, PermissionPrompts: true, Interrupt: true}
}

func (recorder *launchRecorder) Launch(_ context.Context, _ string, launch domain.AgentLaunch) (port.AgentSession, error) {
	recorder.launch = launch
	return &scriptedAgent{work: func() {}, events: make(chan domain.AgentEvent, 8)}, nil
}

func TestWorkspacesSharingStateResumeOnlyTheirOwnSessions(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	base := resolvedTempDir(t)
	stateDir := filepath.Join(base, "shared-state")
	workspaceSessions := map[string]string{"first": "first-session", "second": "second-session"}

	layouts := map[string]fsstate.Layout{}
	for workspaceName, sessionID := range workspaceSessions {
		root := filepath.Join(base, workspaceName)
		newRepo(t, root, map[string]string{"readme.txt": workspaceName + "\n"})
		layout := fsstate.Layout{Root: root, StateDir: stateDir}
		if err := layout.Ensure(); err != nil {
			t.Fatal(err)
		}
		if err := fsstate.NewConversationStore(layout.SessionsDir(), nil).Append(sessionID, domain.AgentReply{Text: workspaceName}); err != nil {
			t.Fatal(err)
		}
		layouts[workspaceName] = layout
	}

	for workspaceName, wantSessionID := range workspaceSessions {
		launcher := &launchRecorder{}
		chat, err := newChat(layouts[workspaceName], launcher).Open(ctx, port.ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := launcher.launch.ResumeSessionID; got != wantSessionID {
			t.Errorf("%s resumed %q, want %q", workspaceName, got, wantSessionID)
		}
		if history := chat.History(); len(history) != 1 || history[0] != (domain.AgentReply{Text: workspaceName}) {
			t.Errorf("%s history %#v", workspaceName, history)
		}
		if err := chat.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
