package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newTicketCloseCommand(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "close <ticket>",
		Short: "Close a ticket, which moves it to the archive",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecret("close reason", reason)
			got, err := api.CloseTicket(cmd.Context(), args[0], client.TicketClosing{Reason: reason, ConfirmPossibleSecret: reason != ""})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Closed "+got.Data.ID, got.Data)
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why it is closed, e.g. \"won't do\" or \"duplicate\"")
	return cmd
}

func newTicketReopenCommand(a *app) *cobra.Command {
	var column string
	cmd := &cobra.Command{
		Use:   "reopen <ticket>",
		Short: "Put a closed ticket back on the board",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.ReopenTicket(cmd.Context(), args[0], column)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Reopened "+got.Data.ID+" in "+got.Data.Column, got.Data)
		},
	}
	cmd.Flags().StringVar(&column, "to", "", "column to put it in: backlog, ready, review or done (default: backlog)")
	return cmd
}
