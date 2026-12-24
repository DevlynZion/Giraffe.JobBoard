package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type enrollData struct {
	Account     string `json:"account"`
	WorktreeUID string `json:"worktree_uid"`
}

func newEnrollCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "enroll",
		Short: "Give this git worktree its own agent account, if it has none yet",
		Long: "Give this git worktree its own agent account, using the board's enrollment credential on this machine.\n" +
			"A worktree that is already enrolled keeps its account. --token and JOBBOARD_TOKEN are not used.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := a.givenBoard(); err != nil {
				return err
			}
			store, instance, err := a.joinedInstance(cmd.Context())
			if err != nil {
				return err
			}
			resolver, err := a.resolver(store, instance)
			if err != nil {
				return err
			}
			who, err := resolver.ResolveAgent(cmd.Context())
			if err != nil {
				return err
			}
			api, err := a.signIn(store, instance, resolver, who)
			if err != nil {
				return err
			}
			me, err := api.WhoAmI(cmd.Context())
			if err != nil {
				return err
			}
			return a.out.As(me.Account).Message(
				"This worktree is enrolled as "+sanitize.Line(me.Account),
				enrollData{Account: me.Account, WorktreeUID: me.WorktreeUID},
			)
		},
	}
}
