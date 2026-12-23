package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type backupData struct {
	Kind       string    `json:"kind"`
	Path       string    `json:"path"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	SizeBytes  int64     `json:"size_bytes"`
	Epoch      int64     `json:"epoch"`
}

func newServerBackupCommand(a *app, host *hostFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "backup",
		Short: "Take a backup of the whole instance now",
		Long: "Take a backup of the whole instance now, into its backups folder. A stopped instance is backed up\n" +
			"directly from the data folder. A running one takes the backup itself: that needs a human who is\n" +
			"signed in to it (jobboard connect, then jobboard login) and who confirms it in the browser.\n" +
			"In maintenance mode it is refused; take the backup before turning the mode on.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := host.dir()
			if err != nil {
				return err
			}
			taken, err := instance.TakeBackup(cmd.Context(), dir, a.info.Version)
			if err == nil {
				return a.printBackup("", *hostBackup(taken))
			}
			if !errors.Is(err, instance.ErrRunning) {
				return err
			}
			status, err := instance.Inspect(cmd.Context(), dir, a.info.Version)
			if err != nil {
				return err
			}
			got, err := a.backupRunning(cmd.Context(), status)
			if err != nil {
				return err
			}
			b := got.Data
			return a.printBackup(got.ActedAs, backupData{
				Kind: b.Kind, Path: b.Path, StartedAt: b.StartedAt, FinishedAt: b.FinishedAt, SizeBytes: b.SizeBytes, Epoch: b.Epoch,
			})
		},
	}
}

func hostBackup(b backup.Backup) *backupData {
	return &backupData{
		Kind: string(b.Kind), Path: b.Path, StartedAt: b.StartedAt, FinishedAt: b.FinishedAt, SizeBytes: b.SizeBytes, Epoch: b.Epoch,
	}
}

func (a *app) printBackup(account string, b backupData) error {
	return a.out.As(account).Message(fmt.Sprintf("Backup taken in %s (%d bytes)", sanitize.Line(b.Path), b.SizeBytes), b)
}

func (a *app) backupRunning(ctx context.Context, host instance.HostStatus) (client.Acted[client.Backup], error) {
	if err := a.checkHostAnswers(ctx, host); err != nil {
		return client.Acted[client.Backup]{}, err
	}
	api, at, err := a.signedInHost(ctx, host)
	if err != nil {
		return client.Acted[client.Backup]{}, err
	}
	taken, err := api.CreateBackup(ctx)
	var refused *client.Error
	if !errors.As(err, &refused) || refused.Code != contract.StepUpRequired || refused.Details.StepUpID == "" {
		return taken, err
	}
	if err := a.awaitBackupStepUp(ctx, api, at, refused.Details); err != nil {
		return client.Acted[client.Backup]{}, err
	}
	return api.CreateBackup(ctx, client.WithStepUp(refused.Details.StepUpID))
}

func (a *app) signedInHost(ctx context.Context, host instance.HostStatus) (*client.Client, client.Instance, error) {
	store, err := client.OpenInstanceStore()
	if err != nil {
		return nil, client.Instance{}, err
	}
	known, err := store.List()
	if err != nil {
		return nil, client.Instance{}, err
	}
	i := slices.IndexFunc(known, func(k client.Instance) bool { return k.UID == host.UID && onInstance(k.Address, host.Address) })
	if i < 0 {
		return nil, client.Instance{}, identity.NotResolved(
			"the instance is running, so it takes the backup itself; connect to it with jobboard connect "+host.Address+" and sign in with jobboard login, or stop it first", nil)
	}
	resolver, err := a.resolver(store, known[i])
	if err != nil {
		return nil, client.Instance{}, err
	}
	who, err := resolver.Resolve(ctx)
	if err != nil {
		return nil, client.Instance{}, err
	}
	api, err := a.signIn(store, known[i], resolver, who)
	return api, known[i], err
}

func (a *app) awaitBackupStepUp(ctx context.Context, api *client.Client, at client.Instance, wanted client.Details) error {
	a.out.Prompt(fmt.Sprintf("To take the backup, confirm it in a browser where you are signed in:\n\n  %s\n\nWaiting up to 5 minutes.\n", sanitize.Line(wanted.URL)))
	if !onInstance(wanted.URL, at.Address) || a.openBrowser(wanted.URL) != nil {
		a.out.Notice("the browser was not opened; open the link yourself")
	}
	for {
		current, err := api.StepUp(ctx, wanted.StepUpID)
		if err != nil {
			return err
		}
		switch current.Status {
		case client.StepUpPending:
		case client.StepUpApproved:
			return nil
		case client.StepUpRejected:
			return &client.Error{Code: contract.Forbidden, Message: "no backup taken: it was rejected in the browser"}
		case client.StepUpExpired:
			return &client.Error{Code: contract.StepUpRequired, Message: "no backup taken: the confirmation expired before it was approved; run the command again"}
		default:
			return fmt.Errorf("no backup taken: the instance answered with the unknown status %q", current.Status)
		}
	}
}
