package cli

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

var errStop = errors.New("stop before the TUI")

type recordingChat struct {
	options port.ChatOptions
}

func (chat *recordingChat) Open(_ context.Context, options port.ChatOptions) (port.ChatSession, error) {
	chat.options = options
	return nil, errStop
}

type invocation struct {
	settings Settings
	options  port.ChatOptions
	err      error
	opened   bool
}

func invoke(t *testing.T, terminal bool, args ...string) invocation {
	t.Helper()
	previous := isTerminal
	isTerminal = func(any) bool { return terminal }
	t.Cleanup(func() { isTerminal = previous })
	var result invocation
	chat := &recordingChat{}
	command := New(func(_ context.Context, settings Settings) (port.Chat, error) {
		result.settings = settings
		result.opened = true
		return chat, nil
	}, Build{Version: "v1.2.3"}, []string{"claude", "other"})
	command.SetArgs(args)
	command.SilenceErrors = true
	result.err = command.ExecuteContext(context.Background())
	result.options = chat.options
	result.options.Warnings = nil
	return result
}

func TestArgumentsAfterDashGoToClaude(t *testing.T) {
	result := invoke(t, true, "--dir", "/work", "--state", "/state", "--new", "--yolo", "--", "--model", "haiku")
	if !errors.Is(result.err, errStop) {
		t.Fatalf("err %v", result.err)
	}
	if want := (Settings{Dir: "/work", StateDir: "/state", AgentType: "claude"}); !reflect.DeepEqual(result.settings, want) {
		t.Errorf("settings %+v", result.settings)
	}
	if want := (port.ChatOptions{New: true, Yolo: true, AgentArgs: []string{"--model", "haiku"}}); !reflect.DeepEqual(result.options, want) {
		t.Errorf("options %+v", result.options)
	}
}

func TestAgentTakesTheCommandAfterDash(t *testing.T) {
	result := invoke(t, true, "--agent", "--", "podman", "exec", "-i", "box", "claude", "--model", "haiku")
	if !errors.Is(result.err, errStop) {
		t.Fatalf("err %v", result.err)
	}
	if want := []string{"podman", "exec", "-i", "box", "claude", "--model", "haiku"}; !reflect.DeepEqual(result.settings.AgentCommand, want) {
		t.Errorf("agent command %q", result.settings.AgentCommand)
	}
	if result.options.AgentArgs != nil {
		t.Errorf("agent args %q", result.options.AgentArgs)
	}
}

func TestAgentKillRunsThroughTheShell(t *testing.T) {
	result := invoke(t, true, "--agent-kill", "podman exec box pkill -f claude", "--agent", "--", "podman", "exec", "-i", "box", "claude")
	if !errors.Is(result.err, errStop) {
		t.Fatalf("err %v", result.err)
	}
	if want := []string{"sh", "-c", "podman exec box pkill -f claude"}; !reflect.DeepEqual(result.settings.AgentKillCommand, want) {
		t.Errorf("kill command %q", result.settings.AgentKillCommand)
	}
}

func TestAgentTypeSelectsTheAdapter(t *testing.T) {
	result := invoke(t, true, "--agent-type", "other", "--agent", "--", "wrapper")
	if !errors.Is(result.err, errStop) {
		t.Fatalf("err %v", result.err)
	}
	if result.settings.AgentType != "other" || !reflect.DeepEqual(result.settings.AgentCommand, []string{"wrapper"}) {
		t.Errorf("settings %+v", result.settings)
	}
}

func TestRejectedInvocations(t *testing.T) {
	for _, args := range [][]string{{"--agent"}, {"--agent", "--"}, {"stray"}, {"stray", "--", "x"}, {"--agent-type", "codex"}} {
		if result := invoke(t, true, args...); result.err == nil || result.opened {
			t.Errorf("%q: err %v, opened %v", args, result.err, result.opened)
		}
	}
}

func TestNeedsATerminalBeforeTouchingTheWorkspace(t *testing.T) {
	if result := invoke(t, false); !errors.Is(result.err, errNeedsTerminal) || result.opened {
		t.Errorf("err %v, opened %v", result.err, result.opened)
	}
}
