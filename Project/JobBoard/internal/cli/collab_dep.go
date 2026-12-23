package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newDepCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dep",
		Short: "Add and remove the dependencies of a ticket",
	}
	cmd.AddCommand(newDepChangeCommand(a, "add", "Record that another ticket blocks this one", "Added %s as a blocker of %s",
		func(ctx context.Context, api *client.Client, ticket, blocker string) (client.Acted[client.Ticket], error) {
			return api.AddDependency(ctx, ticket, blocker)
		}))
	cmd.AddCommand(newDepChangeCommand(a, "remove", "Record that another ticket no longer blocks this one", "Removed %s as a blocker of %s",
		func(ctx context.Context, api *client.Client, ticket, blocker string) (client.Acted[client.Ticket], error) {
			return api.RemoveDependency(ctx, ticket, blocker)
		}))
	return cmd
}

func newDepChangeCommand(a *app, name, short, done string, change func(ctx context.Context, api *client.Client, ticket, blocker string) (client.Acted[client.Ticket], error)) *cobra.Command {
	var blocker string
	cmd := &cobra.Command{
		Use:   name + " <ticket> --blocked-by <ticket>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := change(cmd.Context(), api, args[0], blocker)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf(done, blocker, got.Data.ID), got.Data)
		},
	}
	cmd.Flags().StringVar(&blocker, "blocked-by", "", "the ticket that blocks, e.g. GJ-7")
	_ = cmd.MarkFlagRequired("blocked-by")
	return cmd
}
