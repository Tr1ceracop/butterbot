package cli

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type recordingAsk struct {
	request port.AskRequest
}

func (ask *recordingAsk) Ask(_ context.Context, request port.AskRequest) (string, error) {
	ask.request = request
	return "reply", nil
}

type askInvocation struct {
	settings Settings
	request  port.AskRequest
	output   string
	err      error
}

func invokeAsk(t *testing.T, stdin string, args ...string) askInvocation {
	t.Helper()
	previous := isTerminal
	isTerminal = func(any) bool { return false }
	t.Cleanup(func() { isTerminal = previous })
	var result askInvocation
	ask := &recordingAsk{}
	command := NewAskCommand(func(settings Settings) (port.Ask, error) {
		result.settings = settings
		return ask, nil
	}, []string{"claude"})
	var output strings.Builder
	command.SetArgs(args)
	command.SetIn(strings.NewReader(stdin))
	command.SetOut(&output)
	command.SetErr(&strings.Builder{})
	result.err = command.ExecuteContext(context.Background())
	result.request, result.output = ask.request, output.String()
	result.request.Warnings = nil
	return result
}

func TestAskCommand(t *testing.T) {
	result := invokeAsk(t, "", "--dir", "/repo", "--read-only", "--cost", "cheap", "describe it", "--", "--max-turns", "5")
	if result.err != nil {
		t.Fatal(result.err)
	}
	want := port.AskRequest{Dir: "/repo", Prompt: "describe it", ReadOnly: true, Cost: domain.CostCheap, AgentArgs: []string{"--max-turns", "5"}}
	if !reflect.DeepEqual(result.request, want) {
		t.Errorf("request\n got %+v\nwant %+v", result.request, want)
	}
	if result.output != "reply\n" {
		t.Errorf("output %q", result.output)
	}
}

func TestAskCommandReadsThePromptFromStdin(t *testing.T) {
	result := invokeAsk(t, "from stdin\n", "--dir", "/repo")
	if result.err != nil {
		t.Fatal(result.err)
	}
	if result.request.Prompt != "from stdin\n" || result.request.Cost != domain.CostDefault {
		t.Errorf("request %+v", result.request)
	}
}

func TestAskCommandAgentCommand(t *testing.T) {
	result := invokeAsk(t, "", "--dir", "/repo", "--agent", "p", "--", "podman", "exec", "box", "claude")
	if result.err != nil {
		t.Fatal(result.err)
	}
	if !reflect.DeepEqual(result.settings.AgentCommand, []string{"podman", "exec", "box", "claude"}) || result.request.AgentArgs != nil {
		t.Errorf("settings %+v, request %+v", result.settings, result.request)
	}
}

func TestAskCommandRejects(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{"empty prompt", " \n", nil, "empty"},
		{"two prompt words", "", []string{"one", "two"}, "one argument"},
		{"unknown cost", "", []string{"--cost", "free", "p"}, "unknown --cost"},
		{"read-only yolo", "", []string{"--read-only", "--yolo", "p"}, "exclude"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			result := invokeAsk(t, testCase.stdin, testCase.args...)
			if result.err == nil || !strings.Contains(result.err.Error(), testCase.want) {
				t.Errorf("err %v, want it to mention %q", result.err, testCase.want)
			}
		})
	}
}
