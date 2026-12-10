package cli

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/inbound/tui"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

var errStop = errors.New("stop before the TUI")

// recordingChat fails every Open, unless opens holds the sessions it may
// open, by ID.
type recordingChat struct {
	options port.ChatOptions
	opened  []string
	opens   map[string]bool
}

func (chat *recordingChat) Open(_ context.Context, options port.ChatOptions) (port.ChatSession, error) {
	chat.options = options
	if !chat.opens[options.SessionID] {
		return nil, errStop
	}
	chat.opened = append(chat.opened, options.SessionID)
	return &openedSession{sessionID: options.SessionID}, nil
}

func (chat *recordingChat) Sessions() ([]domain.SessionSummary, error) { return nil, nil }

type openedSession struct {
	port.ChatSession
	sessionID string
}

func (session *openedSession) Workspace() domain.Workspace { return domain.Workspace{Root: "/work"} }
func (session *openedSession) SessionID() string           { return session.sessionID }

type invocation struct {
	settings Settings
	options  port.ChatOptions
	err      error
	opened   bool
}

func invoke(t *testing.T, terminal bool, args ...string) invocation {
	t.Helper()
	return invokeWith(t, &recordingChat{}, terminal, args...)
}

func invokeWith(t *testing.T, chat *recordingChat, terminal bool, args ...string) invocation {
	t.Helper()
	previous := isTerminal
	isTerminal = func(any) bool { return terminal }
	t.Cleanup(func() { isTerminal = previous })
	var result invocation
	command := New(func(_ context.Context, settings Settings) (port.Chat, error) {
		result.settings = settings
		result.opened = true
		return chat, nil
	}, nil, nil, listNoSessions, Build{Version: "v1.2.3"}, []string{"claude", "other"})
	command.SetArgs(args)
	command.SilenceErrors = true
	result.err = command.ExecuteContext(context.Background())
	result.options = chat.options
	result.options.Warnings = nil
	return result
}

func TestArgumentsAfterDashGoToClaude(t *testing.T) {
	result := invoke(t, true, "--dir", "/work", "--state", "/state", "--yolo", "--", "--model", "haiku")
	if !errors.Is(result.err, errStop) {
		t.Fatalf("err %v", result.err)
	}
	if want := (Settings{Dir: "/work", StateDir: "/state", AgentType: "claude"}); !reflect.DeepEqual(result.settings, want) {
		t.Errorf("settings %+v", result.settings)
	}
	if want := (port.ChatOptions{Yolo: true, AgentArgs: []string{"--model", "haiku"}}); !reflect.DeepEqual(result.options, want) {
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
	for _, args := range [][]string{
		{"--agent"}, {"--agent", "--"}, {"stray"}, {"stray", "--", "x"}, {"--agent-type", "codex"},
		{"--new"}, {"-s", "one", "two"}, {"-s", "one", "two", "--", "x"}, {"-c", "-s", "one"}, {"-c", "stray"},
	} {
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

func TestSessionFlagResumesASession(t *testing.T) {
	for _, args := range [][]string{{"-s", "0c07"}, {"--session", "0c07"}, {"-s=0c07"}, {"--session=0c07"}, {"-s", "0c07", "--", "--model", "haiku"}} {
		result := invoke(t, true, args...)
		if !errors.Is(result.err, errStop) {
			t.Fatalf("%q: err %v", args, result.err)
		}
		if result.options.SessionID != "0c07" {
			t.Errorf("%q: options %+v", args, result.options)
		}
		if len(args) > 2 && args[2] == "--" && !reflect.DeepEqual(result.options.AgentArgs, []string{"--model", "haiku"}) {
			t.Errorf("%q: agent args %q", args, result.options.AgentArgs)
		}
	}
}

// fakeTUI plays the user: each run returns the next exit.
func fakeTUI(t *testing.T, exits ...tui.Exit) *[]tui.Options {
	t.Helper()
	var runs []tui.Options
	previous := runTUI
	runTUI = func(_ context.Context, session port.ChatSession, options tui.Options) (tui.Exit, error) {
		runs = append(runs, options)
		if len(runs) > len(exits) {
			return tui.Exit{}, nil
		}
		return exits[len(runs)-1], nil
	}
	t.Cleanup(func() { runTUI = previous })
	return &runs
}

func TestSessionFlagAloneListsTheSessions(t *testing.T) {
	runs := fakeTUI(t)
	chat := &recordingChat{opens: map[string]bool{"": true}}
	for _, args := range [][]string{{"-s"}, {"--session"}, {"-s", "--", "--model", "haiku"}} {
		*runs = nil
		if result := invokeWith(t, chat, true, args...); result.err != nil {
			t.Fatalf("%q: err %v", args, result.err)
		}
		if len(*runs) != 1 || !(*runs)[0].OpenSessions || chat.options.SessionID != "" {
			t.Errorf("%q: runs %+v, options %+v", args, *runs, chat.options)
		}
	}
	*runs = nil
	if result := invokeWith(t, chat, true); result.err != nil || (*runs)[0].OpenSessions {
		t.Errorf("without -s: err %v, runs %+v", result.err, *runs)
	}
}

func TestSwitchingOpensTheChosenSession(t *testing.T) {
	runs := fakeTUI(t, tui.Exit{Switch: true, SessionID: "s2"}, tui.Exit{Switch: true, SessionID: "gone"})
	chat := &recordingChat{opens: map[string]bool{"s1": true, "s2": true}}
	result := invokeWith(t, chat, true, "-s", "s1", "--yolo")
	if result.err != nil {
		t.Fatal(result.err)
	}
	if want := []string{"s1", "s2", "s2"}; !reflect.DeepEqual(chat.opened, want) {
		t.Errorf("opened %v, want %v", chat.opened, want)
	}
	if !chat.options.Yolo {
		t.Error("switching dropped --yolo")
	}
	if len(*runs) != 3 || len((*runs)[2].Notices) != 1 || !strings.Contains((*runs)[2].Notices[0], "opening session gone") {
		t.Errorf("runs %+v", *runs)
	}
}

func listNoSessions(context.Context, Settings) ([]domain.SessionSummary, error) { return nil, nil }

func TestContinueFlagResumesTheLatestSession(t *testing.T) {
	for _, flag := range []string{"-c", "--continue"} {
		result := invoke(t, true, flag, "--", "--model", "haiku")
		if !errors.Is(result.err, errStop) {
			t.Fatalf("%s: err %v", flag, result.err)
		}
		if want := (port.ChatOptions{Continue: true, AgentArgs: []string{"--model", "haiku"}}); !reflect.DeepEqual(result.options, want) {
			t.Errorf("%s: options %+v", flag, result.options)
		}
	}
}

func TestHeaderNameShowsTheAgentDirAndItsBranch(t *testing.T) {
	repos := []domain.WorkspaceRepo{
		{Name: "api", Path: "/work/api", Branch: "feat/x"},
		{Name: "web", Path: "/work/web", Branch: "main"},
	}
	cases := []struct {
		name       string
		workspace  domain.Workspace
		wantName   string
		wantBranch string
	}{
		{"single repo at the root", domain.Workspace{Root: "/repo", AgentDir: "/repo", Repos: []domain.WorkspaceRepo{{Path: "/repo", Branch: "develop"}}}, "repo", "develop"},
		{"multi-repo root", domain.Workspace{Root: "/work", AgentDir: "/work", Repos: repos}, "work", ""},
		{"repo below the root", domain.Workspace{Root: "/work", AgentDir: "/work/api", Repos: repos}, "work/api", "feat/x"},
		{"plain dir below the root", domain.Workspace{Root: "/work", AgentDir: "/work/notes/deep", Repos: repos}, "work/notes/deep", ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			name, branch := headerName(testCase.workspace)
			if name != testCase.wantName || branch != testCase.wantBranch {
				t.Errorf("got %q, %q; want %q, %q", name, branch, testCase.wantName, testCase.wantBranch)
			}
		})
	}
}
