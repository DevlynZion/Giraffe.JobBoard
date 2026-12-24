package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const placeEpic = "epic"

func newEpicCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "epic",
		Short: "Create, read and change epics, which group the tickets of a big feature",
	}
	cmd.AddCommand(newEpicCreateCommand(a))
	cmd.AddCommand(newEpicShowCommand(a))
	cmd.AddCommand(newEpicListCommand(a))
	cmd.AddCommand(newEpicEditCommand(a))
	cmd.AddCommand(newEpicAddCommand(a))
	cmd.AddCommand(newEpicRemoveCommand(a))
	cmd.AddCommand(newEpicBranchCommand(a))
	cmd.AddCommand(newEpicCloseCommand(a))
	cmd.AddCommand(newEpicReopenCommand(a))
	return cmd
}

func addRowFlags(cmd *cobra.Command, page *client.PageOptions, rows string) {
	cmd.Flags().IntVar(&page.Limit, "limit", 0, "number of "+rows+" to show, at most 200 (default: 50)")
	cmd.Flags().StringVar(&page.Cursor, "cursor", "", "show the "+rows+" after this cursor of an earlier answer")
}

func newEpicShowCommand(a *app) *cobra.Command {
	var page client.PageOptions
	cmd := &cobra.Command{
		Use:   "show <epic>",
		Short: "Show an epic with its progress, merge ticket and tickets",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			epic, err := api.Epic(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			filter := client.TicketFilter{
				Epic:    epic.ID,
				Columns: []string{columnBacklog, columnReady, columnInProgress, columnReview, columnDone, columnClosed},
			}
			tickets, err := api.Tickets(cmd.Context(), epic.Board, filter, page)
			if err != nil {
				return err
			}
			return a.out.Epic(epic, tickets)
		},
	}
	addRowFlags(cmd, &page, "tickets")
	return cmd
}

func newEpicListCommand(a *app) *cobra.Command {
	var page client.PageOptions
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the epics of the board with their progress, open ones first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			epics, err := api.Epics(cmd.Context(), board, page)
			if err != nil {
				return err
			}
			return a.out.Epics(epics)
		},
	}
	addRowFlags(cmd, &page, "epics")
	return cmd
}
