package cli

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func newTicketCreateCommand(a *app) *cobra.Command {
	var ticket client.NewTicket
	var descriptionFile string
	var labels []string
	var ready bool
	cmd := &cobra.Command{
		Use:   "create --title <title>",
		Short: "Create a ticket in backlog, or with --ready in ready",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			for i, label := range labels {
				labels[i] = strings.TrimSpace(label)
				if err := validate.NewLabelName(labels[i]); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("description-file") {
				if ticket.Description, err = readDescription(cmd.InOrStdin(), descriptionFile); err != nil {
					return err
				}
			}
			if ready {
				ticket.Column = columnReady
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecret("title", ticket.Title)
			a.warnOfSecret("description", ticket.Description)
			ticket.ConfirmPossibleSecret = true
			got, err := api.CreateTicket(cmd.Context(), board, ticket)
			if err != nil {
				return err
			}
			created := a.addLabels(cmd.Context(), api, got.Data, labels)
			return a.out.As(got.ActedAs).Message("Created "+created.ID+" in "+created.Column, created)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&ticket.Title, "title", "", "title, one line")
	flags.StringVar(&descriptionFile, "description-file", "", "file with the description in Markdown, or - for standard input")
	flags.StringVar(&ticket.Priority, "priority", "", "urgent, high, medium or low (default: the board's setting)")
	flags.StringArrayVar(&labels, "label", nil, "label to add; repeat it for several")
	flags.StringVar(&ticket.Epic, "epic", "", "epic to put the ticket in, e.g. GJ-E3")
	flags.BoolVar(&ready, "ready", false, "create it in ready, which approves it to be picked up")
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func (a *app) addLabels(ctx context.Context, api *client.Client, ticket client.Ticket, labels []string) client.Ticket {
	for _, label := range labels {
		a.warnOfSecret(fieldLabel, label)
		got, err := api.AddLabel(ctx, ticket.ID, client.NewLabel{Name: label, ConfirmPossibleSecret: true})
		if err != nil {
			a.out.Warning(ticket.ID + " is created, but its label " + label + " is not added: " + err.Error())
			continue
		}
		ticket = got.Data
	}
	return ticket
}
