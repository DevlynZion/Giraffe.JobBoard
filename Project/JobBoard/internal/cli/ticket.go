package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func newTicketCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ticket",
		Short: "Create, read and change tickets",
	}
	cmd.AddCommand(newTicketCreateCommand(a))
	cmd.AddCommand(newTicketShowCommand(a))
	cmd.AddCommand(newTicketEditCommand(a))
	cmd.AddCommand(newTicketMoveCommand(a))
	cmd.AddCommand(newTicketCloseCommand(a))
	cmd.AddCommand(newTicketReopenCommand(a))
	cmd.AddCommand(newTicketListCommand(a))
	cmd.AddCommand(newTicketArchiveCommand(a))
	return cmd
}

func newTicketShowCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "show <ticket>",
		Short: "Show a ticket with its description, subtasks, links and comments",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			t, err := api.Ticket(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return a.out.Ticket(t)
		},
	}
}

func readDescription(stdin io.Reader, file string) (string, error) {
	raw, err := readUpTo(validate.MaxDescriptionBytes+1, stdin, file)
	if err != nil {
		failed := invalidInput("description", "the description cannot be read")
		failed.Err = err
		return "", failed
	}
	description := string(raw)
	return description, validate.Description(description)
}
