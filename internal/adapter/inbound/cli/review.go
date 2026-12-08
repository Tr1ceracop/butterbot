package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const reviewLongHelp = `Open the chat on the review of a repo's checked-out branch: its commits
since it left its target branch, all their changes and each commit's own.

The target is the target branch of HEAD's open merge request, else the
branch's upstream when that is another branch, else the default branch
(origin/HEAD, main or master). Only committed changes count.

The merge requests of HEAD, also a detached one, are looked up on the forges
listed in $XDG_CONFIG_HOME/butterbot/forges.json (Forgejo or GitLab, with
their tokens): those whose head is HEAD or, as the fetched remote branches
tell, ahead of it. Of several, a picker chooses one. The review page then
opens on its Overview: description, line threads by file and general
comments; Changes (key 2) shows the diffs. It writes draft comments, visible
only to you: on GitLab as draft notes (also those from its web UI), for
Forgejo in the state dir. It submits them as one review with a verdict, and
warns when the local HEAD is not the merge
request's head. butterbot only reads git, never fetches or
checks out. A token is only sent to its own forge; hosts not listed get no
request.

Without a repo, a workspace of one repo opens its review, a workspace of
several lists them to choose from. Esc leaves the review for the chat.
Each run starts a new session, with the flags of butterbot itself.`

const reviewExamples = `  butterbot review
  butterbot review api
  butterbot review --dir ~/src -- --model haiku`

func newReviewCommand(factories factories, agentTypes []string) *cobra.Command {
	var flags chatFlags
	command := &cobra.Command{
		Use:          "review [flags] [repo] [-- agent args]",
		Short:        "Review the checked-out branch of a workspace repo",
		Long:         reviewLongHelp,
		Example:      reviewExamples,
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			repoArgs, agentArgs := splitAtDash(cmd, args)
			if len(repoArgs) > 1 {
				return errors.New("name one repo; pass agent arguments after --")
			}
			return flags.validate(agentArgs, agentTypes)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			repoArgs, agentArgs := splitAtDash(cmd, args)
			settings, agentArgs := flags.resolve(agentArgs)
			start := startView{review: true}
			if len(repoArgs) == 1 {
				start.reviewRepo = repoArgs[0]
			}
			options := port.ChatOptions{Yolo: flags.yolo, AgentArgs: agentArgs}
			return runChat(cmd, factories, settings, options, start)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return repoCompletions(cmd, factories.review, flags.settings, toComplete)
		},
	}
	flags.register(command, agentTypes)
	return command
}

func repoCompletions(cmd *cobra.Command, newReview ReviewFactory, settings Settings, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	directive := cobra.ShellCompDirectiveNoFileComp
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	review, err := newReview(ctx, settings)
	if err != nil {
		cobra.CompDebugln("opening the review: "+err.Error(), true)
		return nil, directive
	}
	repos, err := review.Repos(ctx)
	if err != nil {
		cobra.CompDebugln("listing repos: "+err.Error(), true)
		return nil, directive
	}
	var completions []cobra.Completion
	for _, repo := range repos {
		if !strings.HasPrefix(repo.Name, toComplete) {
			continue
		}
		if repo.Branch == "" {
			completions = append(completions, repo.Name)
			continue
		}
		completions = append(completions, cobra.CompletionWithDesc(repo.Name, repo.Branch))
	}
	return completions, directive
}
