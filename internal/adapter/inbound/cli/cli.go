// Package cli is the command line of butterbot: flags in, chat TUI out.
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/inbound/tui"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// Settings choose the workspace, its state and the agent before the chat
// service can be wired.
type Settings struct {
	// Dir is the workspace root; empty means found from the working directory.
	Dir string
	// StateDir replaces <root>/.butterbot; empty keeps it.
	StateDir string
	// AgentType selects the agent's adapter.
	AgentType string
	// AgentCommand replaces the adapter's default command; empty keeps it.
	AgentCommand []string
	// AgentKillCommand runs before the agent is killed; empty runs nothing.
	AgentKillCommand []string
}

type ChatFactory func(ctx context.Context, settings Settings) (port.Chat, error)

var errNeedsTerminal = errors.New("butterbot needs a terminal")

const longHelp = `Chat with a coding agent in a workspace, with its tool calls, per-turn diffs
and line-level review comments.

The workspace root is --dir, else the nearest directory from here up (stopping
at $HOME) that holds a .butterbot/, else the git top level, else the working
directory. The agent runs in the root; butterbot keeps its sessions and
snapshots in <root>/.butterbot/, or in --state.

--agent-type picks the agent; "claude" (Claude Code, the default) is the only
one so far.

Arguments after -- go to the agent: by default they are appended to its
command line (claude); with --agent they are the agent command itself, run
instead of claude, and butterbot appends the adapter's flags (stream-json,
permission prompts, --resume, system prompt) to it.

Quitting closes the agent's input and kills it if it does not exit soon.
A wrapper such as podman exec dies on that kill but leaves the agent in the
container running: --agent-kill names a shell command that stops the agent
itself, run before the kill.`

const examples = `  butterbot
  butterbot --new -- --model haiku
  butterbot --dir ~/src/api --yolo
  butterbot --state /tmp/state --agent -- podman exec -i -w "$PWD" sandbox claude
  butterbot --agent-kill 'podman exec sandbox pkill -f claude' --agent -- podman exec -i sandbox claude`

// New takes the agent types the factory knows; the first is the default.
func New(newChat ChatFactory, build Build, agentTypes []string) *cobra.Command {
	var settings Settings
	var newSession, yolo, agentCommand bool
	var agentKillCommand string
	command := &cobra.Command{
		Use:          "butterbot [flags] [-- agent args]",
		Short:        "A terminal front end for coding agents",
		Long:         longHelp,
		Example:      examples,
		Version:      buildVersionText(build),
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if dash := cmd.ArgsLenAtDash(); dash > 0 || dash < 0 && len(args) > 0 {
				return errors.New("pass agent arguments after --")
			}
			if agentCommand && len(args) == 0 {
				return errors.New("--agent needs the agent command after --")
			}
			if !slices.Contains(agentTypes, settings.AgentType) {
				return fmt.Errorf("unknown --agent-type %q (known: %s)", settings.AgentType, strings.Join(agentTypes, ", "))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var agentArgs []string
			if agentCommand {
				settings.AgentCommand = args
			} else {
				agentArgs = args
			}
			if agentKillCommand != "" {
				settings.AgentKillCommand = []string{"sh", "-c", agentKillCommand}
			}
			return runChat(cmd, newChat, settings, port.ChatOptions{New: newSession, Yolo: yolo, AgentArgs: agentArgs})
		},
	}
	command.CompletionOptions.DisableDefaultCmd = true
	command.SetVersionTemplate("{{.Version}}")
	flags := command.Flags()
	flags.StringVar(&settings.Dir, "dir", "", "workspace root (default: found from the working directory)")
	flags.StringVar(&settings.StateDir, "state", "", "state directory (default: <root>/.butterbot)")
	flags.BoolVar(&newSession, "new", false, "start a new session instead of resuming the newest free one")
	flags.BoolVar(&yolo, "yolo", false, "skip the agent's permission prompts (claude: --dangerously-skip-permissions)")
	flags.StringVar(&settings.AgentType, "agent-type", agentTypes[0], "the agent: "+strings.Join(agentTypes, ", "))
	flags.BoolVar(&agentCommand, "agent", false, "the arguments after -- are the agent command, run instead of the agent type's default")
	flags.StringVar(&agentKillCommand, "agent-kill", "", "shell command run before the agent is killed, e.g. to stop it inside a container")
	return command
}

func runChat(cmd *cobra.Command, newChat ChatFactory, settings Settings, options port.ChatOptions) error {
	input, output := cmd.InOrStdin(), cmd.OutOrStdout()
	if !isTerminal(input) || !isTerminal(output) {
		return errNeedsTerminal
	}
	chat, err := newChat(cmd.Context(), settings)
	if err != nil {
		return err
	}
	var warnings bytes.Buffer
	options.Warnings = &warnings
	session, err := chat.Open(cmd.Context(), options)
	if err != nil {
		_, _ = io.Copy(cmd.ErrOrStderr(), &warnings)
		return err
	}
	workspace := session.Workspace()
	var branch string
	if len(workspace.Repos) == 1 && workspace.Repos[0].Path == workspace.Root {
		branch = workspace.Repos[0].Branch
	}
	var notices []string
	if text := strings.TrimSpace(warnings.String()); text != "" {
		notices = strings.Split(text, "\n")
	}
	theme, err := loadTheme()
	if err != nil {
		notices = append(notices, err.Error())
	}
	return tui.Run(cmd.Context(), session, tui.Options{
		Name:    filepath.Base(workspace.Root),
		Branch:  branch,
		RootDir: workspace.Root,
		Notices: notices,
		Theme:   theme,
		Input:   input,
		Output:  output,
	})
}

// loadTheme reads $XDG_CONFIG_HOME/butterbot/theme.json, if there is one.
func loadTheme() (tui.Theme, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return tui.Theme{}, nil
	}
	return tui.LoadTheme(filepath.Join(configDir, "butterbot", "theme.json"))
}

var isTerminal = isTTY

func isTTY(stream any) bool {
	file, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}
