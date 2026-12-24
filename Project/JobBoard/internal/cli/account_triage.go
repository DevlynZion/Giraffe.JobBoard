package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

type changeTriage func(api *client.Client, ctx context.Context, board, agent string, opts ...client.WriteOption) (client.Acted[client.TriageMember], error)

func newTriageCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "triage",
		Short: "Grant and revoke an agent's triage permission on the board, as a human",
		Long: "An agent with the triage permission may approve tickets into Ready, create them there and raise a priority\n" +
			"to urgent or high.",
	}
	cmd.AddCommand(newTriageChangeCommand(a, "grant", "Give an agent the triage permission", "Granted triage to ", (*client.Client).GrantTriage))
	cmd.AddCommand(newTriageChangeCommand(a, "revoke", "Take the triage permission from an agent", "Revoked triage from ", (*client.Client).RevokeTriage))
	return cmd
}

func newTriageChangeCommand(a *app, verb, short, done string, change changeTriage) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " <agent>",
		Short: short + ", after you confirm it in the browser",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.TriageMember], error) {
				return change(api, cmd.Context(), board, args[0], opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(done+got.Data.Account+" on board "+got.Data.Board, got.Data)
		},
	}
}
