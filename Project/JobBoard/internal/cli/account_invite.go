package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newInviteCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "invite <suggested-name>",
		Short: "Invite another human with a link that works once",
		Long: "Create an invitation, after you confirm it in the browser, and print its link and code. They are shown only\n" +
			"once. The invited human may choose another name.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.NewInvitation], error) {
				return api.Invite(cmd.Context(), args[0], opts...)
			})
			if err != nil {
				return err
			}
			text := fmt.Sprintf("Invited %s, until %s", got.Data.SuggestedName, instant(got.Data.ExpiresAt))
			if got.Data.JoinURL == "" {
				a.out.Warning("the answer with the link and code was lost; invite again")
			} else {
				text += "\nLink: " + got.Data.JoinURL + "\nCode: " + got.Data.Code
			}
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
}

func instant(at time.Time) string {
	return at.UTC().Format(time.RFC3339)
}
