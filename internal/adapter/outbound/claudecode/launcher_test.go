package claudecode

import (
	"slices"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestLaunchFlags(t *testing.T) {
	base := []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--replay-user-messages",
	}
	for _, testCase := range []struct {
		name   string
		launch domain.AgentLaunch
		tail   []string
	}{
		{"new session asks for permissions", domain.AgentLaunch{},
			[]string{"--permission-prompt-tool", "stdio"}},
		{"yolo", domain.AgentLaunch{SkipPermissions: true},
			[]string{"--dangerously-skip-permissions"}},
		{"resume with prompt and extra args",
			domain.AgentLaunch{ResumeSessionID: "s1", SystemPrompt: "be brief", ExtraArgs: []string{"--model", "haiku"}},
			[]string{"--permission-prompt-tool", "stdio", "--append-system-prompt", "be brief", "--resume", "s1", "--model", "haiku"}},
		{"read-only and cheap, extra args last to override the model",
			domain.AgentLaunch{ReadOnly: true, Cost: domain.CostCheap, ExtraArgs: []string{"--model", "sonnet"}},
			[]string{"--permission-prompt-tool", "stdio", "--tools", "Read,Grep,Glob", "--strict-mcp-config", "--model", "haiku", "--model", "sonnet"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got, want := launchFlags(testCase.launch), append(slices.Clone(base), testCase.tail...); !slices.Equal(got, want) {
				t.Errorf("flags\n got %q\nwant %q", got, want)
			}
		})
	}
}
