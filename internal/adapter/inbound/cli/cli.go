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
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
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

// SessionLister lists the sessions of the workspace settings choose, for
// shell completion: unlike opening a chat, it leaves no state behind.
type SessionLister func(ctx context.Context, settings Settings) ([]domain.SessionSummary, error)

var errNeedsTerminal = errors.New("butterbot needs a terminal")

// listSessionsValue is --session without an ID. pflag reads "-s <id>" as
// this value and <id> as an argument, which sessionArgument takes back.
const listSessionsValue = "list"

var runTUI = tui.Run

const longHelp = `Chat with a coding agent in a workspace, with its tool calls, per-turn diffs
and line-level review comments.

The workspace root is --dir, else the nearest directory from here up (stopping
at $HOME) that holds a .butterbot/, else the git top level, else the working
directory. The agent runs in the root; butterbot keeps its sessions and
snapshots in <root>/.butterbot/, or in --state.

Each run starts a new session. --session <id> resumes one; a unique prefix of
its ID will do, such as the short ID in the status bar. --session alone opens
the list of sessions, as :sessions does in the chat. --continue resumes the
most recently used session no other butterbot has open.

"butterbot completion bash|zsh|fish" prints a shell completion script; it
completes --session with the workspace's sessions, newest first.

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
  butterbot -- --model haiku
  butterbot -s 0c078ae2
  butterbot -s
  butterbot -c
  source <(butterbot completion zsh)
  butterbot --dir ~/src/api --yolo
  butterbot --state /tmp/state --agent -- podman exec -i -w "$PWD" sandbox claude
  butterbot --agent-kill 'podman exec sandbox pkill -f claude' --agent -- podman exec -i sandbox claude`

// New takes the agent types the factory knows; the first is the default.
func New(newChat ChatFactory, listSessions SessionLister, build Build, agentTypes []string) *cobra.Command {
	var settings Settings
	var sessionID string
	var continueSession, yolo, agentCommand bool
	var agentKillCommand string
	command := &cobra.Command{
		Use:          "butterbot [flags] [-- agent args]",
		Short:        "A terminal front end for coding agents",
		Long:         longHelp,
		Example:      examples,
		Version:      buildVersionText(build),
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			_, agentArgs := sessionArgument(cmd, sessionID, args)
			beforeDash := cmd.ArgsLenAtDash()
			if beforeDash < 0 {
				beforeDash = len(args)
			}
			if taken := len(args) - len(agentArgs); beforeDash > taken {
				return errors.New("pass agent arguments after --")
			}
			if agentCommand && len(agentArgs) == 0 {
				return errors.New("--agent needs the agent command after --")
			}
			if !slices.Contains(agentTypes, settings.AgentType) {
				return fmt.Errorf("unknown --agent-type %q (known: %s)", settings.AgentType, strings.Join(agentTypes, ", "))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			chosenSession, args := sessionArgument(cmd, sessionID, args)
			var agentArgs []string
			if agentCommand {
				settings.AgentCommand = args
			} else {
				agentArgs = args
			}
			if agentKillCommand != "" {
				settings.AgentKillCommand = []string{"sh", "-c", agentKillCommand}
			}
			options := port.ChatOptions{SessionID: chosenSession, Continue: continueSession, Yolo: yolo, AgentArgs: agentArgs}
			return runChat(cmd, newChat, settings, options, sessionID == listSessionsValue && chosenSession == "")
		},
	}
	command.CompletionOptions.DisableDefaultCmd = true
	completeSessions := func(cmd *cobra.Command, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return sessionCompletions(cmd, listSessions, settings, toComplete)
	}
	// pflag reads "-s <tab>" as -s without a value, so its ID completes as
	// an argument.
	command.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if sessionID != listSessionsValue || len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeSessions(cmd, toComplete)
	}
	command.AddCommand(newCompletionCommand())
	command.SetVersionTemplate("{{.Version}}")
	flags := command.Flags()
	flags.StringVar(&settings.Dir, "dir", "", "workspace root (default: found from the working directory)")
	flags.StringVar(&settings.StateDir, "state", "", "state directory (default: <root>/.butterbot)")
	flags.StringVarP(&sessionID, "session", "s", "", "resume the session with this `id` or ID prefix; alone, list the sessions")
	flags.Lookup("session").NoOptDefVal = listSessionsValue
	flags.BoolVarP(&continueSession, "continue", "c", false, "resume the most recently used session not open elsewhere")
	command.MarkFlagsMutuallyExclusive("session", "continue")
	_ = command.RegisterFlagCompletionFunc("session", func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeSessions(cmd, toComplete)
	})
	flags.BoolVar(&yolo, "yolo", false, "skip the agent's permission prompts (claude: --dangerously-skip-permissions)")
	flags.StringVar(&settings.AgentType, "agent-type", agentTypes[0], "the agent: "+strings.Join(agentTypes, ", "))
	flags.BoolVar(&agentCommand, "agent", false, "the arguments after -- are the agent command, run instead of the agent type's default")
	flags.StringVar(&agentKillCommand, "agent-kill", "", "shell command run before the agent is killed, e.g. to stop it inside a container")
	return command
}

// sessionArgument splits "-s <id>" back into the session's ID and the
// arguments after it; the rest are the agent's. With no ID after -s, it
// returns "" for the session.
func sessionArgument(cmd *cobra.Command, sessionID string, args []string) (string, []string) {
	if sessionID != listSessionsValue {
		return sessionID, args
	}
	beforeDash := cmd.ArgsLenAtDash()
	if beforeDash < 0 {
		beforeDash = len(args)
	}
	if beforeDash == 1 {
		return args[0], args[1:]
	}
	return "", args
}

// runChat runs the TUI on a session, and on the next one each time the
// user switches. A session that fails to open sends the user back to the
// one they left.
func runChat(cmd *cobra.Command, newChat ChatFactory, settings Settings, options port.ChatOptions, openSessions bool) error {
	input, output := cmd.InOrStdin(), cmd.OutOrStdout()
	if !isTerminal(input) || !isTerminal(output) {
		return errNeedsTerminal
	}
	chat, err := newChat(cmd.Context(), settings)
	if err != nil {
		return err
	}
	theme, themeErr := loadTheme()
	var notices []string
	if themeErr != nil {
		notices = append(notices, themeErr.Error())
	}
	switching, previousSessionID := false, ""
	for {
		var warnings bytes.Buffer
		options.Warnings = &warnings
		session, err := chat.Open(cmd.Context(), options)
		if err != nil && switching {
			notices = []string{fmt.Sprintf("opening session %s: %v", sessionName(options.SessionID), err)}
			options.SessionID, switching = previousSessionID, false
			continue
		}
		if err != nil {
			_, _ = io.Copy(cmd.ErrOrStderr(), &warnings)
			return err
		}
		if text := strings.TrimSpace(warnings.String()); text != "" {
			notices = append(notices, strings.Split(text, "\n")...)
		}
		workspace := session.Workspace()
		var branch string
		if len(workspace.Repos) == 1 && workspace.Repos[0].Path == workspace.Root {
			branch = workspace.Repos[0].Branch
		}
		exit, err := runTUI(cmd.Context(), session, tui.Options{
			Name:         filepath.Base(workspace.Root),
			Branch:       branch,
			RootDir:      workspace.Root,
			Notices:      notices,
			Theme:        theme,
			Input:        input,
			Output:       output,
			ListSessions: chat.Sessions,
			OpenSessions: openSessions,
		})
		if err != nil || !exit.Switch {
			return err
		}
		previousSessionID = session.SessionID()
		options.SessionID, switching = exit.SessionID, true
		notices, openSessions = nil, false
	}
}

func sessionName(sessionID string) string {
	if sessionID == "" {
		return "new"
	}
	return sessionID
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
