package claudecode

import (
	"context"
	"slices"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// DefaultCommand runs Claude Code from PATH.
var DefaultCommand = []string{"claude"}

var readOnlyTools = []string{"Read", "Grep", "Glob"}

var costModels = map[domain.Cost]string{domain.CostCheap: "haiku"}

// Launcher runs an agent command that speaks Claude Code's stream-json,
// e.g. claude itself or a wrapper running it in a container.
type Launcher struct {
	spawner     port.ProcessSpawner
	command     []string
	killCommand []string
}

var _ port.AgentLauncher = (*Launcher)(nil)

// NewLauncher appends the launch's flags to command; an empty command is
// DefaultCommand. killCommand, if set, runs before the agent is killed, for
// a wrapper that would orphan claude, see port.ProcessSpec.KillArgv.
func NewLauncher(spawner port.ProcessSpawner, command, killCommand []string) *Launcher {
	if len(command) == 0 {
		command = DefaultCommand
	}
	return &Launcher{spawner: spawner, command: slices.Clone(command), killCommand: slices.Clone(killCommand)}
}

func (launcher *Launcher) Capabilities() domain.AgentCapabilities {
	return domain.AgentCapabilities{Resume: true, PermissionPrompts: true, Interrupt: true, MidTurnMessages: true, ModelChoice: true, MCPServers: true, ReviewTools: true}
}

func (launcher *Launcher) Launch(ctx context.Context, dir string, launch domain.AgentLaunch) (port.AgentSession, error) {
	process, err := launcher.spawner.Spawn(ctx, port.ProcessSpec{
		Dir:      dir,
		Argv:     append(slices.Clone(launcher.command), launchFlags(launch)...),
		KillArgv: launcher.killCommand,
	})
	if err != nil {
		return nil, err
	}
	return startSession(process, dir), nil
}

// launchFlags make claude speak stream-json both ways, so the session
// writes messages and answers to stdin and reads events from stdout.
func launchFlags(launch domain.AgentLaunch) []string {
	flags := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--replay-user-messages",
	}
	if launch.SkipPermissions {
		flags = append(flags, "--dangerously-skip-permissions")
	} else {
		flags = append(flags, "--permission-prompt-tool", "stdio")
	}
	systemPrompt := launch.SystemPrompt
	if launch.ReviewTools && !launch.ReadOnly {
		flags = append(flags, "--mcp-config", reviewMCPConfig, "--allowedTools", strings.Join(reviewToolNames(), ","))
		systemPrompt = strings.TrimSpace(systemPrompt + "\n\n" + reviewPrompt())
	}
	if systemPrompt != "" {
		flags = append(flags, "--append-system-prompt", systemPrompt)
	}
	if launch.ResumeSessionID != "" {
		flags = append(flags, "--resume", launch.ResumeSessionID)
	}
	if launch.ReadOnly {
		// --strict-mcp-config without --mcp-config drops every MCP server, whose tools may write.
		flags = append(flags, "--tools", strings.Join(readOnlyTools, ","), "--strict-mcp-config")
	}
	if model, ok := costModels[launch.Cost]; ok {
		flags = append(flags, "--model", model)
	}
	return append(flags, launch.ExtraArgs...)
}
