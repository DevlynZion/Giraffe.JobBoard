package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
)

type maintenanceData struct {
	Maintenance bool `json:"maintenance"`
	Changed     bool `json:"changed"`
}

func newServerMaintenanceCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maintenance",
		Short: "Turn maintenance mode on or off",
		Long: "Turn maintenance mode on before planned work and off after it. While it is on, the instance\n" +
			"refuses changes and pauses all timers; reading still works. The commands write to the instance\n" +
			"data folder directly, so they need access to that folder; the instance may be running.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newMaintenanceSwitch(a, "on", true, "Refuse changes and pause all timers", "changes are refused and timers are paused"))
	cmd.AddCommand(newMaintenanceSwitch(a, "off", false, "Accept changes again and let timers continue after a grace period", "changes are accepted and timers continue after a grace period"))
	return cmd
}

func newMaintenanceSwitch(a *app, use string, on bool, short, effect string) *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := dataDirOrDefault(dataDir)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			changed, err := instance.SetMaintenance(ctx, dir, on, a.info.Version)
			if err != nil {
				return err
			}
			already := ""
			if !changed {
				already = "already "
			}
			return a.out.Message(
				fmt.Sprintf("Maintenance mode is %s%s: %s.", already, use, effect),
				maintenanceData{Maintenance: on, Changed: changed},
			)
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "", dataDirUsage)
	return cmd
}
