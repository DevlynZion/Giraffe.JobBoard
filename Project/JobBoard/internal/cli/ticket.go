package cli

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const standardInput = "-"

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

func readDescription(stdin io.Reader, path string) (string, error) {
	var raw []byte
	var err error
	if path == standardInput {
		raw, err = io.ReadAll(stdin)
	} else {
		raw, err = os.ReadFile(filepath.Clean(path))
	}
	if err != nil {
		return "", &client.Error{
			Code:    contract.InvalidInput,
			Message: "the description cannot be read",
			Details: client.Details{Field: "description"},
			Err:     err,
		}
	}
	description := string(raw)
	return description, validate.Description(description)
}

func (a *app) warnOfSecret(field, text string) {
	var kinds []string
	for _, found := range secretscan.Scan(text) {
		if kind := string(found.Kind); !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) > 0 {
		a.out.Warning("the " + field + " looks like it contains a credential (" + strings.Join(kinds, ", ") +
			"); if it is real, revoke it and take it out of the ticket")
	}
}
