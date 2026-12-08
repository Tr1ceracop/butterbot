package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const forgesLongHelp = `Open the chat on the forges merge requests are looked up on, as :forges
does: $XDG_CONFIG_HOME/butterbot/forges.json, with each forge's host, type,
token source and the result of its last test.

a adds a forge, prefilled with the host of a workspace repo's remote that is
not listed yet; e edits, x deletes. The token comes from the environment
(FORGEJO_TOKEN, else FORGEJO_ACCESS_TOKEN; GITLAB_TOKEN), a command
(token_command, e.g. glab config get token --host <host>) or the file itself,
which is then written readable by you only. Saving replaces the file at once;
an open review page uses the new forges on its next lookup (r).

t tests every token, on a workspace repo on its host if there is one. GitLab:
the token's scopes and expiry, and your role on the repo. Forgejo: your rights
on the repo, and its write scope through a review posted to pull request 0,
which never exists, so nothing is written. A token is only sent to its own
forge.

An invalid file is shown with its error and not changed.`

func newForgesCommand(factories factories, agentTypes []string) *cobra.Command {
	var flags chatFlags
	command := &cobra.Command{
		Use:          "forges [flags] [-- agent args]",
		Short:        "List, edit and test the forges of merge requests",
		Long:         forgesLongHelp,
		Example:      "  butterbot forges",
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			ownArgs, agentArgs := splitAtDash(cmd, args)
			if len(ownArgs) > 0 {
				return errors.New("forges takes no arguments; pass agent arguments after --")
			}
			return flags.validate(agentArgs, agentTypes)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			_, agentArgs := splitAtDash(cmd, args)
			settings, agentArgs := flags.resolve(agentArgs)
			options := port.ChatOptions{Yolo: flags.yolo, AgentArgs: agentArgs}
			return runChat(cmd, factories, settings, options, startView{forges: true})
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	flags.register(command, agentTypes)
	return command
}
