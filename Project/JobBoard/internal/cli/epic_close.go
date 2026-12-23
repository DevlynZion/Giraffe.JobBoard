package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func newEpicCloseCommand(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "close <epic>",
		Short: "Close an epic, which moves it to the archive",
		Long: "Close an epic. While it has tickets that are not closed, only a human can close it: the command shows how\n" +
			"many are unfinished, asks for confirmation and closes them too; --yes skips the question, not the warning.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.CloseEpic(cmd.Context(), args[0], false)
			var asked *client.Error
			if errors.As(err, &asked) && asked.Code == contract.Conflict && asked.Details.Field == client.FieldConfirmOpenTickets {
				if err := a.confirm(cmd.InOrStdin(), asked, asked.Details.Reason, "not closed", yes); err != nil {
					return err
				}
				got, err = api.CloseEpic(cmd.Context(), args[0], true)
			}
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Closed "+got.Data.ID, got.Data)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "close it and its remaining tickets without asking")
	return cmd
}

func newEpicReopenCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "reopen <epic>",
		Short: "Open a closed epic again; its tickets stay closed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.ReopenEpic(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Reopened "+got.Data.ID, got.Data)
		},
	}
}
