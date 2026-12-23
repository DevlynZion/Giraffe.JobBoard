package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const fieldSubtask = "subtask"

func newSubtaskCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "subtask",
		Short: "Add, check and remove the subtasks of a ticket",
	}
	cmd.AddCommand(newSubtaskAddCommand(a))
	cmd.AddCommand(newSubtaskChangeCommand(a, "check", "Mark a subtask as done", "Checked",
		func(ctx context.Context, api *client.Client, id int64) (client.Acted[client.Subtask], error) {
			return api.SetSubtaskDone(ctx, id, true)
		}))
	cmd.AddCommand(newSubtaskChangeCommand(a, "uncheck", "Mark a subtask as not done", "Unchecked",
		func(ctx context.Context, api *client.Client, id int64) (client.Acted[client.Subtask], error) {
			return api.SetSubtaskDone(ctx, id, false)
		}))
	cmd.AddCommand(newSubtaskChangeCommand(a, "remove", "Remove a subtask", "Removed",
		func(ctx context.Context, api *client.Client, id int64) (client.Acted[client.Subtask], error) {
			return api.RemoveSubtask(ctx, id)
		}))
	return cmd
}

func newSubtaskAddCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "add <ticket> <text>",
		Short: "Add a subtask at the end of the list",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecret(fieldSubtask, args[1])
			got, err := api.AddSubtask(cmd.Context(), args[0], client.NewSubtask{Text: args[1], ConfirmPossibleSecret: true})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Added subtask %d to %s", got.Data.ID, args[0]), got.Data)
		},
	}
}

func newSubtaskChangeCommand(a *app, name, short, done string, change func(context.Context, *client.Client, int64) (client.Acted[client.Subtask], error)) *cobra.Command {
	return &cobra.Command{
		Use:   name + " <subtask-id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := itemID(fieldSubtask, args[0])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := change(cmd.Context(), api, id)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("%s subtask %d", done, got.Data.ID), got.Data)
		},
	}
}
