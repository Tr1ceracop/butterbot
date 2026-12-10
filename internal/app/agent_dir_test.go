package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type dirRecorder struct {
	dirs  []string
	agent *scriptedAgent
}

func (recorder *dirRecorder) Capabilities() domain.AgentCapabilities {
	return domain.AgentCapabilities{Resume: true, PermissionPrompts: true, Interrupt: true}
}

func (recorder *dirRecorder) Launch(_ context.Context, dir string, _ domain.AgentLaunch) (port.AgentSession, error) {
	recorder.dirs = append(recorder.dirs, dir)
	recorder.agent = &scriptedAgent{work: func() {}, events: make(chan domain.AgentEvent, 8)}
	return recorder.agent, nil
}

func TestSessionsRememberTheDirTheyBeganIn(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	home := resolvedTempDir(t)
	root := filepath.Join(home, "project")
	api := newRepo(t, filepath.Join(root, "api"), map[string]string{"internal/x.txt": "x\n"})
	newRepo(t, filepath.Join(root, "web"), nil)
	mkdirs(t, filepath.Join(root, fsstate.DirName))

	inAPI := locate(t, fsstate.LayoutOptions{WorkingDir: filepath.Join(api, "internal"), Home: home})
	if inAPI.Root != root || inAPI.AgentDir != api {
		t.Fatalf("layout %+v", inAPI)
	}
	launcher := &dirRecorder{}
	chat, err := newChat(inAPI, launcher).Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	launcher.agent.events <- domain.SessionStarted{SessionID: "api-session"}
	for update := range chat.Updates() {
		if _, bound := update.(domain.SessionBound); bound {
			break
		}
	}
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}

	inRoot := locate(t, fsstate.LayoutOptions{WorkingDir: root, Home: home})
	service := newChat(inRoot, launcher)
	sessions, err := service.Sessions()
	if err != nil || len(sessions) != 1 || sessions[0].AgentDir != api {
		t.Fatalf("sessions %+v, %v", sessions, err)
	}
	if _, err := service.Open(ctx, port.ChatOptions{Continue: true}); !errors.Is(err, domain.ErrNoSessionToResume) {
		t.Errorf("--continue from the root: got %v, want %v", err, domain.ErrNoSessionToResume)
	}
	var warnings strings.Builder
	resumed, err := service.Open(ctx, port.ChatOptions{SessionID: "api-session", Warnings: &warnings})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if want := []string{api, root}; len(launcher.dirs) != 2 || launcher.dirs[0] != want[0] || launcher.dirs[1] != want[1] {
		t.Errorf("launched in %v, want %v", launcher.dirs, want)
	}
	if !strings.Contains(warnings.String(), "began in "+api) {
		t.Errorf("warnings %q", warnings.String())
	}
}
