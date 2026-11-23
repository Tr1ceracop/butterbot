package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// AskFactory builds the use case for the agent settings choose; ask keeps
// no state, so only the agent fields matter.
type AskFactory func(settings Settings) (port.Ask, error)

const askLongHelp = `Send one prompt to the agent and print its final reply, without the chat
and without saving a session. The prompt is the argument, or else stdin.

Nobody is there to answer permission prompts: every tool call that asks is
denied, unless --yolo. --read-only limits the agent to tools that read the
directory. --cost picks the agent's model by price instead of by name, so
the call works with any --agent-type (claude: cheap is haiku).

Arguments after -- go to the agent, as for butterbot itself.`

const askExamples = `  butterbot ask "What does this repo do?"
  git diff | butterbot ask --read-only --cost cheap
  butterbot ask --dir ~/src/api --read-only "Summarize the layout" -- --max-turns 20`

func NewAskCommand(newAsk AskFactory, agentTypes []string) *cobra.Command {
	var settings Settings
	var readOnly, yolo, agentCommand bool
	var cost, agentKillCommand string
	command := &cobra.Command{
		Use:          "ask [flags] [prompt] [-- agent args]",
		Short:        "Send one prompt to the agent and print its reply",
		Long:         askLongHelp,
		Example:      askExamples,
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			promptArgs, agentArgs := splitAtDash(cmd, args)
			if len(promptArgs) > 1 {
				return errors.New("pass the prompt as one argument, or on stdin")
			}
			if agentCommand && len(agentArgs) == 0 {
				return errors.New("--agent needs the agent command after --")
			}
			if readOnly && yolo {
				return errors.New("--read-only and --yolo exclude each other")
			}
			if !slices.Contains(agentTypes, settings.AgentType) {
				return fmt.Errorf("unknown --agent-type %q (known: %s)", settings.AgentType, strings.Join(agentTypes, ", "))
			}
			if cost != costDefaultName && (cost == "" || !slices.Contains(domain.Costs, domain.Cost(cost))) {
				return fmt.Errorf("unknown --cost %q (known: %s)", cost, costNames())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			promptArgs, agentArgs := splitAtDash(cmd, args)
			if agentCommand {
				settings.AgentCommand, agentArgs = agentArgs, nil
			}
			if agentKillCommand != "" {
				settings.AgentKillCommand = []string{"sh", "-c", agentKillCommand}
			}
			prompt, err := readPrompt(cmd.InOrStdin(), promptArgs)
			if err != nil {
				return err
			}
			if settings.Dir == "" {
				if settings.Dir, err = os.Getwd(); err != nil {
					return err
				}
			}
			ask, err := newAsk(settings)
			if err != nil {
				return err
			}
			requestCost := domain.Cost(cost)
			if requestCost == costDefaultName {
				requestCost = domain.CostDefault
			}
			reply, err := ask.Ask(cmd.Context(), port.AskRequest{
				Dir:       settings.Dir,
				Prompt:    prompt,
				ReadOnly:  readOnly,
				Yolo:      yolo,
				Cost:      requestCost,
				AgentArgs: agentArgs,
				Warnings:  cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), reply)
			return err
		},
	}
	flags := command.Flags()
	flags.StringVar(&settings.Dir, "dir", "", "directory the agent runs in (default: the working directory)")
	flags.BoolVar(&readOnly, "read-only", false, "limit the agent to tools that read the directory")
	flags.BoolVar(&yolo, "yolo", false, "run every tool call without asking (claude: --dangerously-skip-permissions)")
	flags.StringVar(&cost, "cost", costDefaultName, "the agent's model by price: "+costNames())
	flags.StringVar(&settings.AgentType, "agent-type", agentTypes[0], "the agent: "+strings.Join(agentTypes, ", "))
	flags.BoolVar(&agentCommand, "agent", false, "the arguments after -- are the agent command, run instead of the agent type's default")
	flags.StringVar(&agentKillCommand, "agent-kill", "", "shell command run before the agent is killed, e.g. to stop it inside a container")
	_ = command.RegisterFlagCompletionFunc("cost", func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return strings.Split(costNames(), ", "), cobra.ShellCompDirectiveNoFileComp
	})
	return command
}

// costDefaultName stands for domain.CostDefault, which is empty.
const costDefaultName = "default"

func costNames() string {
	names := make([]string, 0, len(domain.Costs))
	for _, cost := range domain.Costs {
		if cost == domain.CostDefault {
			names = append(names, costDefaultName)
			continue
		}
		names = append(names, string(cost))
	}
	return strings.Join(names, ", ")
}

func splitAtDash(cmd *cobra.Command, args []string) ([]string, []string) {
	beforeDash := cmd.ArgsLenAtDash()
	if beforeDash < 0 {
		return args, nil
	}
	return args[:beforeDash], args[beforeDash:]
}

func readPrompt(stdin io.Reader, promptArgs []string) (string, error) {
	prompt := ""
	if len(promptArgs) == 1 {
		prompt = promptArgs[0]
	} else {
		if isTerminal(stdin) {
			return "", errors.New("pass the prompt as an argument, or pipe it to stdin")
		}
		content, err := io.ReadAll(stdin)
		if err != nil {
			return "", err
		}
		prompt = string(content)
	}
	if strings.TrimSpace(prompt) == "" {
		return "", errors.New("the prompt is empty")
	}
	return prompt, nil
}
