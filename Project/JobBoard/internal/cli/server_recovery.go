package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
)

func newServerRecoveryCodeCommand(info BuildInfo) *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:   "recovery-code <account>",
		Short: "Issue a one-time code for a human who lost their passkeys",
		Long: "Issue a one-time recovery code for a human account that lost its passkeys. It writes to the\n" +
			"instance data folder directly, so it needs access to that folder; the instance may be running.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := dataDirOrDefault(dataDir)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			issued, err := instance.IssueRecoveryCode(ctx, dir, args[0], info.Version)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Recovery code for %s (shown once, works once, until %s): %s\nRegister a new passkey: open %s\n",
				issued.Recovery.Account, issued.Recovery.ExpiresAt.Local().Format(time.RFC3339), issued.Code, issued.URL)
			return err
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "", dataDirUsage)
	return cmd
}
