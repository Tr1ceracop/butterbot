package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func newCompletionCommand() *cobra.Command {
	return &cobra.Command{
		Use:       "completion bash|zsh|fish",
		Short:     "Print a shell completion script",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []cobra.Completion{"bash", "zsh", "fish"},
		RunE: func(cmd *cobra.Command, args []string) error {
			output := cmd.OutOrStdout()
			switch args[0] {
			case "bash":
				return cmd.Root().GenBashCompletionV2(output, true)
			case "zsh":
				return cmd.Root().GenZshCompletion(output)
			}
			return cmd.Root().GenFishCompletion(output, true)
		},
	}
}

// sessionCompletions offers the sessions' IDs, newest first, described by
// when they were used and how they began.
func sessionCompletions(cmd *cobra.Command, listSessions SessionLister, settings Settings, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	directive := cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	sessions, err := listSessions(ctx, settings)
	if err != nil {
		cobra.CompDebugln("listing sessions: "+err.Error(), true)
		return nil, directive
	}
	var completions []cobra.Completion
	for _, summary := range sessions {
		if !strings.HasPrefix(summary.ID, toComplete) {
			continue
		}
		details := []string{summary.LastUsed.Format("Jan 2 15:04"), fmt.Sprintf("%d turns", summary.Turns)}
		if firstMessage, _, _ := strings.Cut(strings.TrimSpace(summary.FirstMessage), "\n"); firstMessage != "" {
			details = append(details, firstMessage)
		}
		if summary.InUse {
			details = append(details, "open")
		}
		completions = append(completions, cobra.CompletionWithDesc(summary.ID, strings.Join(details, " · ")))
	}
	return completions, directive
}
