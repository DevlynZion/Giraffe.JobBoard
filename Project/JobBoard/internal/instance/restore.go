package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const LockFileName = "instance.lock"

var ErrRunning = errors.New("the instance in this data folder is running: stop it first")

type Restored struct {
	Backup string
	Epoch  int64
	At     time.Time
}

func Restore(ctx context.Context, dataDir, from, appVersion string) (out Restored, err error) {
	if strings.TrimSpace(dataDir) == "" {
		return Restored{}, ErrNoDataDir
	}
	dataDir, err = filepath.Abs(dataDir)
	if err != nil {
		return Restored{}, fmt.Errorf("instance: data folder: %w", err)
	}
	if _, err := os.Stat(dataDir); err != nil {
		return Restored{}, fmt.Errorf("instance: data folder: %w", err)
	}
	unlock, err := lockDataDir(dataDir)
	if err != nil {
		return Restored{}, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	file, _, err := ReadFile(dataDir)
	if err != nil {
		return Restored{}, err
	}
	paths, err := instancePaths(dataDir, file)
	if err != nil {
		return Restored{}, err
	}
	restore := backup.Restore{
		DataDir:    dataDir,
		Root:       paths.Backups,
		AppVersion: appVersion,
		StartEpoch: func(ctx context.Context, st *store.Store, name string) error {
			epoch, err := epochs(st, write.New(st, time.Now)).Start(ctx, name)
			out.Epoch, out.At = epoch.Number, epoch.RestoredAt
			return err
		},
	}
	out.Backup, err = restore.Run(ctx, from)
	if errors.Is(err, store.ErrInUse) {
		err = fmt.Errorf("%w (%w)", ErrRunning, err)
	}
	if err != nil {
		return Restored{}, err
	}
	return out, nil
}

func epochs(st *store.Store, p *write.Pipeline) *instancesvc.Epochs {
	return instancesvc.NewEpochs(st, p, claim.EndForNewEpoch)
}

func lockDataDir(dataDir string) (unlock func() error, err error) {
	path := filepath.Join(dataDir, LockFileName)
	unlock, err = filelock.TryLock(path)
	if errors.Is(err, filelock.ErrLocked) {
		return nil, fmt.Errorf("%w (%s)", ErrRunning, dataDir)
	}
	if err != nil {
		return nil, fmt.Errorf("instance: lock %s: %w", path, err)
	}
	if err := clearProcess(dataDir); err != nil {
		return nil, errors.Join(err, unlock())
	}
	return unlock, nil
}
