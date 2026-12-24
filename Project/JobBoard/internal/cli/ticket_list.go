package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func addPageFlags(cmd *cobra.Command, page *client.PageOptions, text *string) {
	cmd.Flags().StringVar(text, "q", "", "only tickets whose title, description and comments together hold every word")
	cmd.Flags().IntVar(&page.Limit, "limit", 0, "number of tickets to show, at most 200 (default: 50)")
	cmd.Flags().StringVar(&page.Cursor, "cursor", "", "show the page after this cursor of an earlier answer")
}

func newTicketListCommand(a *app) *cobra.Command {
	var filter client.TicketFilter
	var page client.PageOptions
	var blocked, flagged bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List or search the tickets of the board, one line per ticket",
		Long: "List the tickets of the board, from backlog to review unless --column asks for other columns. All given\n" +
			"filters must match.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("blocked") {
				filter.Blocked = &blocked
			}
			if cmd.Flags().Changed("flagged") {
				filter.Flagged = &flagged
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.Tickets(cmd.Context(), board, filter, page)
			if err != nil {
				return err
			}
			return a.out.List(got)
		},
	}
	flags := cmd.Flags()
	flags.StringSliceVar(&filter.Columns, "column", nil, "backlog, ready, in_progress, review, done or closed; repeat it or separate several with commas")
	flags.StringVar(&filter.Label, "label", "", "only tickets with this label")
	flags.StringVar(&filter.Priority, "priority", "", "only tickets of this priority: urgent, high, medium or low")
	flags.StringVar(&filter.Assignee, "assignee", "", "only tickets assigned to this account")
	flags.StringVar(&filter.Holder, "holder", "", "only tickets this account has claimed or in review")
	flags.StringVar(&filter.AIAgent, "agent", "", "only tickets that request this AI agent, e.g. claude")
	flags.StringVar(&filter.Epic, "epic", "", "only tickets of this epic, e.g. GJ-E3")
	flags.BoolVar(&blocked, "blocked", false, "only blocked tickets; --blocked=false for only those that are not")
	flags.BoolVar(&flagged, "flagged", false, "only tickets that need attention; --flagged=false for only those that do not")
	addPageFlags(cmd, &page, &filter.Text)
	return cmd
}

func newTicketArchiveCommand(a *app) *cobra.Command {
	var filter client.TicketFilter
	var page client.PageOptions
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "List or search the closed tickets of the board, last closed first",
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
			got, err := api.ArchivedTickets(cmd.Context(), board, filter, page)
			if err != nil {
				return err
			}
			return a.out.Archive(got)
		},
	}
	addPageFlags(cmd, &page, &filter.Text)
	return cmd
}
