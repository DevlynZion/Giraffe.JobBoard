package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newSecurityLogCommand(a *app) *cobra.Command {
	var filter client.SecurityLogFilter
	var page client.PageOptions
	var since string
	cmd := &cobra.Command{
		Use:   "security-log",
		Short: "List the security events of the instance, newest first, as a human",
		Long: "List the security events of the whole instance, newest first, as a human. All given filters must match what\n" +
			"was recorded; --board shows only the events about that board.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			if filter.Board, err = a.givenBoard(cmd); err != nil {
				return err
			}
			if cmd.Flags().Changed("since") {
				if filter.Since, err = parseMoment("since", since); err != nil {
					return err
				}
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			entries, err := api.SecurityLog(cmd.Context(), filter, page)
			if err != nil {
				return err
			}
			return a.out.SecurityLog(entries)
		},
	}
	cmd.Flags().StringVar(&filter.Event, "event", "", "only this kind of event, e.g. signin.fail")
	cmd.Flags().StringVar(&filter.Account, flagAccount, "", "only events of the account with this name")
	cmd.Flags().StringVar(&since, "since", "", "only events since "+momentForm)
	addRowFlags(cmd, &page, "events")
	return cmd
}
