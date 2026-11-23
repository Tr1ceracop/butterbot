package ask

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type fakeLauncher struct {
	session *fakeSession
	dir     string
	launch  domain.AgentLaunch
}

func (launcher *fakeLauncher) Capabilities() domain.AgentCapabilities {
	return domain.AgentCapabilities{}
}

func (launcher *fakeLauncher) Launch(_ context.Context, dir string, launch domain.AgentLaunch) (port.AgentSession, error) {
	launcher.dir, launcher.launch = dir, launch
	return launcher.session, nil
}

// fakeSession replays its script once a message is sent.
type fakeSession struct {
	port.AgentSession
	script  []domain.AgentEvent
	events  chan domain.AgentEvent
	sent    []string
	answers []domain.PermissionDecision
	killed  bool
	closed  bool
}

func newFakeSession(script ...domain.AgentEvent) *fakeSession {
	return &fakeSession{script: script, events: make(chan domain.AgentEvent, len(script))}
}

func (session *fakeSession) Events() <-chan domain.AgentEvent { return session.events }

func (session *fakeSession) Send(_ context.Context, text string) error {
	session.sent = append(session.sent, text)
	for _, event := range session.script {
		session.events <- event
	}
	close(session.events)
	return nil
}

func (session *fakeSession) AnswerPermission(_ context.Context, _ string, decision domain.PermissionDecision) error {
	session.answers = append(session.answers, decision)
	return nil
}

func (session *fakeSession) Close() error {
	session.closed = true
	return nil
}

func (session *fakeSession) Kill() error {
	session.killed = true
	return nil
}

func TestAskReturnsTheTurnsResultAndDeniesPermissions(t *testing.T) {
	session := newFakeSession(
		domain.AgentText{Text: "looking"},
		domain.PermissionRequested{RequestID: "r1", Tool: "Bash"},
		domain.AgentText{Text: "draft"},
		domain.TurnEnded{Status: domain.TurnSucceeded, Result: "  the answer\n"},
	)
	launcher := &fakeLauncher{session: session}
	var warnings strings.Builder
	reply, err := New(launcher).Ask(context.Background(), port.AskRequest{
		Dir: "/repo", Prompt: "describe", ReadOnly: true, Cost: domain.CostCheap,
		AgentArgs: []string{"--x"}, Warnings: &warnings,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply != "the answer" {
		t.Errorf("reply %q", reply)
	}
	want := domain.AgentLaunch{ReadOnly: true, Cost: domain.CostCheap, ExtraArgs: []string{"--x"}}
	if launcher.dir != "/repo" || launcher.launch.ReadOnly != want.ReadOnly || launcher.launch.Cost != want.Cost ||
		!slices.Equal(launcher.launch.ExtraArgs, want.ExtraArgs) || launcher.launch.SkipPermissions {
		t.Errorf("launched in %q with %+v", launcher.dir, launcher.launch)
	}
	if !slices.Equal(session.sent, []string{"describe"}) {
		t.Errorf("sent %q", session.sent)
	}
	if len(session.answers) != 1 || session.answers[0].Allow {
		t.Errorf("answers %+v", session.answers)
	}
	if !session.closed || session.killed {
		t.Errorf("closed %v, killed %v", session.closed, session.killed)
	}
}

func TestAskFallsBackToTheLastTopLevelText(t *testing.T) {
	session := newFakeSession(
		domain.AgentText{Text: "top"},
		domain.AgentText{Text: "from a subagent", ParentToolUseID: "t1"},
		domain.TurnEnded{Status: domain.TurnSucceeded},
	)
	reply, err := New(&fakeLauncher{session: session}).Ask(context.Background(), port.AskRequest{Prompt: "p"})
	if err != nil || reply != "top" {
		t.Errorf("reply %q, err %v", reply, err)
	}
}

func TestAskFails(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		script []domain.AgentEvent
		want   string
	}{
		{"failed turn", []domain.AgentEvent{domain.TurnEnded{Status: domain.TurnFailed, Result: "rate limited"}}, "rate limited"},
		{"exit before the reply", []domain.AgentEvent{domain.AgentExited{Err: errors.New("boom")}}, "boom"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			session := newFakeSession(testCase.script...)
			_, err := New(&fakeLauncher{session: session}).Ask(context.Background(), port.AskRequest{Prompt: "p"})
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Errorf("err %v, want it to mention %q", err, testCase.want)
			}
			if !session.killed {
				t.Error("agent not killed")
			}
		})
	}
}
