package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func newTicketEditCommand(a *app) *cobra.Command {
	var edit client.TicketEdit
	var descriptionFile string
	cmd := &cobra.Command{
		Use:   "edit <ticket>",
		Short: "Change fields of a ticket",
		Long: "Change only the fields that are given; an empty value clears the assignee, the AI agent, the AI model or\n" +
			"the branch. When somebody else changed the ticket in the meantime, a new title or description is refused\n" +
			"with the exit code of conflict; read the ticket again before you repeat the command.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("description-file") {
				description, err := readDescription(cmd.InOrStdin(), descriptionFile)
				if err != nil {
					return err
				}
				edit.Description = &description
			}
			if edit == (client.TicketEdit{}) {
				return &client.Error{Code: contract.InvalidInput, Message: "nothing to change: give at least one field, e.g. --title"}
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			before, err := api.Ticket(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			edit.Revision = before.Revision
			if edit.Title != nil {
				a.warnOfSecret("title", *edit.Title)
			}
			if edit.Description != nil {
				a.warnOfSecret("description", *edit.Description)
			}
			edit.ConfirmPossibleSecret = edit.Title != nil || edit.Description != nil
			got, err := api.EditTicket(cmd.Context(), args[0], edit)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(editedText(before, got.Data), got.Data)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&descriptionFile, "description-file", "", "file with the new description in Markdown, or - for standard input")
	for _, field := range []struct {
		name, usage string
		value       **string
	}{
		{"title", "new title, one line", &edit.Title},
		{"priority", "urgent, high, medium or low", &edit.Priority},
		{"assignee", "account that should do the ticket", &edit.Assignee},
		{"agent", "ID of the AI agent that should do the ticket, e.g. claude", &edit.AIAgent},
		{"model", "ID of the AI model to use, e.g. claude-opus-5-5", &edit.AIModel},
		{"branch", "branch the work is on", &edit.Branch},
		{"base-branch", "branch the work merges into", &edit.BaseBranch},
	} {
		flags.Var(givenText{field.value}, field.name, field.usage)
	}
	return cmd
}

func editedText(before, after client.Ticket) string {
	if after.Revision == before.Revision {
		return after.ID + " already has these values; nothing changed"
	}
	text := fmt.Sprintf("Edited %s, now at revision %d", after.ID, after.Revision)
	if before.Column == columnReady && after.Column == columnBacklog {
		text += "; it went back to backlog and needs approval into ready again"
	}
	return text
}

type givenText struct {
	value **string
}

func (g givenText) Set(text string) error {
	*g.value = &text
	return nil
}

func (g givenText) String() string {
	if g.value == nil || *g.value == nil {
		return ""
	}
	return **g.value
}

func (g givenText) Type() string {
	return "string"
}
