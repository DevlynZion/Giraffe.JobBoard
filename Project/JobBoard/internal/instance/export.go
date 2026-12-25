package instance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/export"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func Export(ctx context.Context, dataDir, board, to, appVersion string) (out export.Exported, err error) {
	dataDir, err = existingDataDir(dataDir)
	if err != nil {
		return export.Exported{}, err
	}
	err = onHost(ctx, dataDir, appVersion, func(st *store.Store, _ File, _ *backup.Service) error {
		if _, err := instancesvc.NewMaintenance(st, nil, nil).Status(ctx); err != nil {
			return err
		}
		var err error
		out, err = export.Write(ctx, st, to, export.Options{Board: board, AppVersion: appVersion, Now: time.Now()})
		return err
	})
	return out, err
}

func Import(ctx context.Context, dataDir, from, appVersion string) (out export.Imported, err error) {
	dataDir, err = existingDataDir(dataDir)
	if err != nil {
		return export.Imported{}, err
	}
	unlock, err := lockDataDir(ctx, dataDir)
	running := errors.Is(err, ErrRunning) && serving(dataDir)
	if err != nil && !running {
		return export.Imported{}, err
	}
	if !running {
		defer func() { err = errors.Join(err, unlock()) }()
	}
	err = onHost(ctx, dataDir, appVersion, func(st *store.Store, _ File, _ *backup.Service) error {
		if _, err := instancesvc.NewMaintenance(st, nil, nil).Status(ctx); err != nil {
			return err
		}
		var err error
		out, err = export.Read(ctx, st, write.New(st, time.Now), from, export.ImportOptions{NeedsMaintenance: running})
		if err != nil {
			return fmt.Errorf("nothing was imported: %w", err)
		}
		return nil
	})
	return out, err
}
