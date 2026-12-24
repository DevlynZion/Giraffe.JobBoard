package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

type gitHubAppData struct {
	AppID          int64 `json:"app_id"`
	InstallationID int64 `json:"installation_id"`
}

func newServerGitHubCommand(a *app, host *hostFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "github",
		Short: "Set up the instance's own GitHub App credential",
		Long: "Set up the credential of the optional GitHub integration: the instance's own GitHub App, which has\n" +
			"a request budget of its own. Without one the instance never contacts GitHub.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newGitHubSetAppCommand(a, host))
	return cmd
}

func newGitHubSetAppCommand(a *app, host *hostFlags) *cobra.Command {
	var app instance.GitHubApp
	var keyFile string
	cmd := &cobra.Command{
		Use:   "set-app",
		Short: "Set or replace the GitHub App and its private key",
		Long: "Set or replace the GitHub App the instance uses. The App ID and installation ID go into\n" +
			"instance.json; the private key is copied into the owner-only secrets folder of the instance and is\n" +
			"never shown, so the downloaded key file can be deleted afterwards. The command writes to the\n" +
			"instance data folder directly, so it needs access to that folder; a running instance uses the new\n" +
			"credential from its next call to GitHub. The command itself does not contact GitHub.",
		Example: "  jobboard server github set-app --app-id 123456 --installation-id 7890123 --key-file my-app.private-key.pem",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if app.AppID <= 0 {
				return positiveID("app-id")
			}
			if app.InstallationID <= 0 {
				return positiveID("installation-id")
			}
			key, err := os.ReadFile(filepath.Clean(keyFile))
			if err != nil {
				return fmt.Errorf("read the key file: %w", err)
			}
			dir, err := host.dir()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			err = instance.SetGitHubApp(ctx, dir, app, key, a.info.Version)
			if errors.Is(err, github.ErrBadKey) {
				return errs.With(errs.ErrInvalidInput, errs.Details{Field: "key-file", Reason: github.ErrBadKey.Error()})
			}
			if err != nil {
				return err
			}
			return a.out.Message(
				fmt.Sprintf("GitHub App %d with installation %d is set. Its private key is in %s.", app.AppID, app.InstallationID, instance.GitHubKeyPath(dir)),
				gitHubAppData{AppID: app.AppID, InstallationID: app.InstallationID},
			)
		},
	}
	cmd.Flags().Int64Var(&app.AppID, "app-id", 0, "App ID of the GitHub App")
	cmd.Flags().Int64Var(&app.InstallationID, "installation-id", 0, "ID of the App's installation on the account that owns the repositories")
	cmd.Flags().StringVar(&keyFile, "key-file", "", "file with the App's private key (PEM)")
	for _, name := range []string{"app-id", "installation-id", "key-file"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func positiveID(flag string) error {
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: flag, Reason: "must be a positive number"})
}
