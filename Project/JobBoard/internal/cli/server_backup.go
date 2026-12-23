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
	api, err := a.signedInHost(ctx, host)
	if err != nil {
		return client.Acted[client.Backup]{}, err
	}
	return withStepUpOr(ctx, a, api, "no backup taken", func(opts ...client.WriteOption) (client.Acted[client.Backup], error) {
		return api.CreateBackup(ctx, opts...)
	})
}

func (a *app) signedInHost(ctx context.Context, host instance.HostStatus) (*client.Client, error) {
	store, err := client.OpenInstanceStore()
	if err != nil {
		return nil, err
	}
	known, err := store.List()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(known, func(k client.Instance) bool { return k.UID == host.UID && onInstance(k.Address, host.Address) })
	if i < 0 {
		return nil, identity.NotResolved(
			"the instance is running, so it takes the backup itself; connect to it with jobboard connect "+host.Address+" and sign in with jobboard login, or stop it first", nil)
	}
	resolver, err := a.resolver(store, known[i])
	if err != nil {
		return nil, err
	}
	who, err := resolver.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	return a.signIn(store, known[i], resolver, who)
}
