package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newTicketMoveCommand(a *app) *cobra.Command {
	var position client.Position
	cmd := &cobra.Command{
		Use:   "move <ticket> <column>",
		Short: "Move a ticket to another column, or to another place in its column",
		Long: "Move a ticket to backlog, ready, review or done. It goes to the bottom of a new column unless --before or\n" +
			"--after names another place. A ticket enters in_progress only with a claim: use claim or claim-next.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			move := client.TicketMove{To: args[1]}
			if position != (client.Position{}) {
				move.Position = &position
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.MoveTicket(cmd.Context(), args[0], move)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Moved "+got.Data.ID+" to "+got.Data.Column, got.Data)
		},
	}
	cmd.Flags().StringVar(&position.Before, "before", "", "ticket of that column to place it before")
	cmd.Flags().StringVar(&position.After, "after", "", "ticket of that column to place it after")
	cmd.MarkFlagsMutuallyExclusive("before", "after")
	return cmd
}
