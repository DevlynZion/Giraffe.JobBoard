package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
)

type restoreData struct {
	RestoredAt time.Time `json:"restored_at"`
	Backup     string    `json:"backup"`
	Epoch      int64     `json:"epoch"`
}

func newServerRestoreCommand(a *app, host *hostFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "restore <backup>",
		Short: "Replace the instance's data with a backup",
		Long: "Replace the instance's data with a backup, given as its folder or, for one in the instance's\n" +
			"backups folder, its name. Stop the instance first. Everything written after the backup is lost,\n" +
			"except the security log, revocations, disabled accounts and used ticket and epic numbers. All\n" +
			"claims, agent sessions and web sessions end; tickets in Review stay with their authors.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := host.dir()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			restored, err := instance.Restore(ctx, dir, args[0], a.info.Version)
			if err != nil {
				return err
			}
			return a.out.Message(
				fmt.Sprintf("Instance restored at %s from %s. Changes made after that backup are lost.\n"+
					"All claims, agent sessions and web sessions have ended (epoch %d): agents must claim again and people must sign in to the web UI again.\n"+
					"CLI and agent tokens that are in the backup keep working, except those that security.db records as revoked or whose account it records as disabled.\n"+
					"If security.db came from the backup too, tokens revoked and accounts disabled after the backup work again: read the runbook before you start the instance.",
					restored.At.Local().Format(time.RFC3339), restored.Backup, restored.Epoch),
				restoreData{RestoredAt: restored.At.UTC(), Backup: restored.Backup, Epoch: restored.Epoch},
			)
		},
	}
}
