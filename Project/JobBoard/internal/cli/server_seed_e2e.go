//go:build e2e

package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
)

type seededSessionData struct {
	Account string `json:"account"`
	Cookie  string `json:"cookie"`
	Value   string `json:"value"`
}

func addTestServerCommands(server *cobra.Command, a *app, host *hostFlags) {
	server.AddCommand(&cobra.Command{
		Use:   "seed-session <account> --data-dir <folder>",
		Short: "Create a human account with a signed-in web session, for the end-to-end tests only",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if host.dataDir == "" {
				return invalidInput("data-dir", "give the folder of a test instance; there is no default")
			}
			created, err := instance.SeedSession(cmd.Context(), host.dataDir, args[0], a.info.Version)
			if err != nil {
				return err
			}
			return a.out.Message("Session of "+args[0]+": "+created.Value, seededSessionData{
				Account: args[0], Cookie: session.CookieName, Value: created.Value,
			})
		},
	})
}
