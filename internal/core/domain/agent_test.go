package domain

import (
	"slices"
	"testing"
)

func TestAgentLaunchArgv(t *testing.T) {
	base := []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages",
	}
	for _, testCase := range []struct {
		name   string
		launch AgentLaunch
		tail   []string
	}{
		{"new session asks for permissions", AgentLaunch{},
			[]string{"--permission-prompt-tool", "stdio"}},
		{"yolo", AgentLaunch{SkipPermissions: true},
			[]string{"--dangerously-skip-permissions"}},
		{"resume with prompt and extra args",
			AgentLaunch{ResumeSessionID: "s1", SystemPrompt: "be brief", ExtraArgs: []string{"--model", "haiku"}},
			[]string{"--permission-prompt-tool", "stdio", "--append-system-prompt", "be brief", "--resume", "s1", "--model", "haiku"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got, want := testCase.launch.Argv(), append(slices.Clone(base), testCase.tail...); !slices.Equal(got, want) {
				t.Errorf("argv\n got %q\nwant %q", got, want)
			}
		})
	}
}
