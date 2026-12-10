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

// ReviewFactory builds the branch review of the workspace settings choose.
// Like SessionLister it leaves no state behind, so completion may use it.
type ReviewFactory func(ctx context.Context, settings Settings) (port.Review, error)

// ForgesFactory builds the forge settings :forges edits. Like
// ReviewFactory it leaves no state behind.
type ForgesFactory func(ctx context.Context, settings Settings) (port.ForgeSettings, error)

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
directory. butterbot keeps its sessions and snapshots in <root>/.butterbot/, or
in --state. The agent runs in the git top level of the working directory when
that is inside the root, else in the working directory; with --dir, in the
root.

Each run starts a new session. --session <id> resumes one; a unique prefix of
its ID will do, such as the short ID in the status bar. --session alone opens
the list of sessions, as :sessions does in the chat. --continue resumes the
most recently used session that began where the agent runs and no other
butterbot has open.

"butterbot review [repo]" opens the chat on the review of a repo's
checked-out branch, as :review does in the chat. "butterbot forges" opens it
on the forges merge requests are looked up on, as :forges does.

"butterbot completion bash|zsh|fish" prints a shell completion script; it
completes --session with the workspace's sessions, newest first, and review
with the workspace's repos.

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
  butterbot review api
  source <(butterbot completion zsh)
  butterbot --dir ~/src/api --yolo
  butterbot --state /tmp/state --agent -- podman exec -i -w "$PWD" sandbox claude
  butterbot --agent-kill 'podman exec sandbox pkill -f claude' --agent -- podman exec -i sandbox claude`

// chatFlags are the flags of the commands that open the chat.
type chatFlags struct {
	settings         Settings
	yolo             bool
	agentCommand     bool
	agentKillCommand string
}

func (flags *chatFlags) register(command *cobra.Command, agentTypes []string) {
	flagSet := command.Flags()
	flagSet.StringVar(&flags.settings.Dir, "dir", "", "workspace root (default: found from the working directory)")
	flagSet.StringVar(&flags.settings.StateDir, "state", "", "state directory (default: <root>/.butterbot)")
	flagSet.BoolVar(&flags.yolo, "yolo", false, "skip the agent's permission prompts (claude: --dangerously-skip-permissions)")
	flagSet.StringVar(&flags.settings.AgentType, "agent-type", agentTypes[0], "the agent: "+strings.Join(agentTypes, ", "))
	flagSet.BoolVar(&flags.agentCommand, "agent", false, "the arguments after -- are the agent command, run instead of the agent type's default")
	flagSet.StringVar(&flags.agentKillCommand, "agent-kill", "", "shell command run before the agent is killed, e.g. to stop it inside a container")
}

func (flags *chatFlags) validate(agentArgs []string, agentTypes []string) error {
	if flags.agentCommand && len(agentArgs) == 0 {
		return errors.New("--agent needs the agent command after --")
	}
	if !slices.Contains(agentTypes, flags.settings.AgentType) {
		return fmt.Errorf("unknown --agent-type %q (known: %s)", flags.settings.AgentType, strings.Join(agentTypes, ", "))
	}
	return nil
}

// resolve splits the arguments after -- into the agent command or the
// agent's arguments.
func (flags *chatFlags) resolve(args []string) (Settings, []string) {
	settings := flags.settings
	var agentArgs []string
	if flags.agentCommand {
		settings.AgentCommand = args
	} else {
		agentArgs = args
	}
	if flags.agentKillCommand != "" {
		settings.AgentKillCommand = []string{"sh", "-c", flags.agentKillCommand}
	}
	return settings, agentArgs
}

// New takes the agent types the factories know; the first is the default.
// A nil newReview leaves the review out, a nil newForges the forges.
func New(newChat ChatFactory, newReview ReviewFactory, newForges ForgesFactory, listSessions SessionLister, build Build, agentTypes []string) *cobra.Command {
	var flags chatFlags
	var sessionID string
	var continueSession bool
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
			return flags.validate(agentArgs, agentTypes)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			chosenSession, args := sessionArgument(cmd, sessionID, args)
			settings, agentArgs := flags.resolve(args)
			options := port.ChatOptions{SessionID: chosenSession, Continue: continueSession, Yolo: flags.yolo, AgentArgs: agentArgs}
			start := startView{sessions: sessionID == listSessionsValue && chosenSession == ""}
			return runChat(cmd, factories{chat: newChat, review: newReview, forges: newForges}, settings, options, start)
		},
	}
	command.CompletionOptions.DisableDefaultCmd = true
	completeSessions := func(cmd *cobra.Command, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return sessionCompletions(cmd, listSessions, flags.settings, toComplete)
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
	if newReview != nil {
		command.AddCommand(newReviewCommand(factories{chat: newChat, review: newReview, forges: newForges}, agentTypes))
	}
	if newForges != nil {
		command.AddCommand(newForgesCommand(factories{chat: newChat, review: newReview, forges: newForges}, agentTypes))
	}
	command.SetVersionTemplate("{{.Version}}")
	flags.register(command, agentTypes)
	flagSet := command.Flags()
	flagSet.StringVarP(&sessionID, "session", "s", "", "resume the session with this `id` or ID prefix; alone, list the sessions")
	flagSet.Lookup("session").NoOptDefVal = listSessionsValue
	flagSet.BoolVarP(&continueSession, "continue", "c", false, "resume the most recently used session begun here and not open elsewhere")
	command.MarkFlagsMutuallyExclusive("session", "continue")
	_ = command.RegisterFlagCompletionFunc("session", func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeSessions(cmd, toComplete)
	})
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

type factories struct {
	chat   ChatFactory
	review ReviewFactory
	forges ForgesFactory
}

// startView is what the TUI shows first instead of the chat.
type startView struct {
	sessions bool
	review   bool
	// reviewRepo is the repo review opens on; empty lets the user choose
	// when the workspace has several.
	reviewRepo string
	forges     bool
}

// runChat runs the TUI on a session, and on the next one each time the
// user switches. A session that fails to open sends the user back to the
// one they left.
func runChat(cmd *cobra.Command, factories factories, settings Settings, options port.ChatOptions, start startView) error {
	input, output := cmd.InOrStdin(), cmd.OutOrStdout()
	if !isTerminal(input) || !isTerminal(output) {
		return errNeedsTerminal
	}
	chat, err := factories.chat(cmd.Context(), settings)
	if err != nil {
		return err
	}
	var review port.Review
	if factories.review != nil {
		if review, err = factories.review(cmd.Context(), settings); err != nil {
			return err
		}
	}
	var forgeSettings port.ForgeSettings
	if factories.forges != nil {
		if forgeSettings, err = factories.forges(cmd.Context(), settings); err != nil {
			return err
		}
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
		name, branch := headerName(workspace)
		exit, err := runTUI(cmd.Context(), session, tui.Options{
			Name:         name,
			Branch:       branch,
			RootDir:      workspace.Root,
			Notices:      notices,
			Theme:        theme,
			Input:        input,
			Output:       output,
			ListSessions: chat.Sessions,
			OpenSessions: start.sessions,
			Review:       review,
			OpenReview:   start.review,
			ReviewRepo:   start.reviewRepo,
			Forges:       forgeSettings,
			OpenForges:   start.forges,
		})
		if err != nil || !exit.Switch {
			return err
		}
		previousSessionID = session.SessionID()
		options.SessionID, switching = exit.SessionID, true
		notices, start = nil, startView{}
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

// headerName names the workspace and, when the agent runs below its root,
// the agent's directory, e.g. "project/api"; branch is the agent dir's.
func headerName(workspace domain.Workspace) (name, branch string) {
	agentDir := workspace.AgentDir
	if agentDir == "" {
		agentDir = workspace.Root
	}
	name = filepath.Base(workspace.Root)
	if relative, err := filepath.Rel(workspace.Root, agentDir); err == nil && relative != "." {
		name += string(filepath.Separator) + relative
	}
	for _, repo := range workspace.Repos {
		if repo.Path == agentDir {
			branch = repo.Branch
		}
	}
	return name, branch
}
