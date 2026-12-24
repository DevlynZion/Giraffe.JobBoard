package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const fieldLabel = "label"

func newLabelCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "label",
		Short: "Add and remove the labels of a ticket",
	}
	cmd.AddCommand(newLabelAddCommand(a))
	cmd.AddCommand(newLabelRemoveCommand(a))
	return cmd
}

func newLabelAddCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "add <ticket> <name>",
		Short: "Add a label, which is created on its first use",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecret(fieldLabel, args[1])
			got, err := api.AddLabel(cmd.Context(), args[0], client.NewLabel{Name: args[1], ConfirmPossibleSecret: true})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Added label %q to %s", args[1], got.Data.ID), got.Data)
		},
	}
}

func newLabelRemoveCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <ticket> <name>",
		Short: "Remove a label from a ticket",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.RemoveLabel(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Removed label %q from %s", args[1], got.Data.ID), got.Data)
		},
	}
}
