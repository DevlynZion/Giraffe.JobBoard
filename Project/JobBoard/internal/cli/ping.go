package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type pingData struct {
	Instance string `json:"instance"`
	Address  string `json:"address"`
	Status   string `json:"status"`
}

func newPingCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ping",
		Short: "Check that the instance answers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, instance, err := a.publicClient()
			if err != nil {
				return err
			}
			health, err := api.Health(cmd.Context())
			if err != nil {
				return err
			}
			return a.out.Message(
				fmt.Sprintf("%s at %s: %s", sanitize.Line(instance.Name), instance.Address, sanitize.Line(health.Status)),
				pingData{Instance: instance.Name, Address: instance.Address, Status: health.Status},
			)
		},
	}
}
