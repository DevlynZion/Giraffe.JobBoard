package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type pingData struct {
	Instance string   `json:"instance"`
	Address  string   `json:"address"`
	Status   string   `json:"status"`
	Reasons  []string `json:"reasons,omitempty"`
}

func newPingCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ping",
		Short: "Check that the instance answers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, instance, err := a.publicClient(cmd.Context())
			if err != nil {
				return err
			}
			health, err := api.Health(cmd.Context())
			if err != nil {
				return err
			}
			return a.out.Message(
				fmt.Sprintf("%s at %s: %s", sanitize.Line(instance.Name), instance.Address, pingStatus(health)),
				pingData{Instance: instance.Name, Address: instance.Address, Status: health.Status, Reasons: health.Reasons},
			)
		},
	}
}

func pingStatus(health client.Health) string {
	status := sanitize.Line(health.Status)
	if len(health.Reasons) == 0 {
		return status
	}
	reasons := make([]string, len(health.Reasons))
	for i, reason := range health.Reasons {
		reasons[i] = sanitize.Line(reason)
	}
	return fmt.Sprintf("%s (%s)", status, strings.Join(reasons, ", "))
}
