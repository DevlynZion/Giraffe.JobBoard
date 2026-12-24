package instance

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	LockFileName      = "instance.lock"
	probeWait         = 100 * time.Millisecond
	probeInterval     = 10 * time.Millisecond
	lockRetryInterval = 50 * time.Millisecond
)

var (
	ErrRunning = errors.New("the instance in this data folder is running: stop it first")

	lockWait = 5 * time.Second
)

func InUse(dataDir string) (bool, error) {
	if _, err := os.Stat(filepath.Join(dataDir, LockFileName)); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	unlock, err := probeDataDir(context.Background(), dataDir)
	if errors.Is(err, ErrRunning) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, unlock()
}

func lockDataDir(ctx context.Context, dataDir string) (unlock func() error, err error) {
	return retryLock(ctx, dataDir, lockWait, lockRetryInterval)
}

func probeDataDir(ctx context.Context, dataDir string) (unlock func() error, err error) {
	return retryLock(ctx, dataDir, probeWait, probeInterval)
}

func retryLock(ctx context.Context, dataDir string, wait, interval time.Duration) (unlock func() error, err error) {
	cancelled := waitFree(ctx, wait, interval, func() bool {
		unlock, err = tryLockDataDir(dataDir)
		return !errors.Is(err, ErrRunning) || serving(dataDir)
	})
	if cancelled != nil {
		return nil, cancelled
	}
	return unlock, err
}

func waitForReaders(ctx context.Context, dataDir string) error {
	return waitFree(ctx, lockWait, lockRetryInterval, func() bool {
		for _, name := range []string{store.TaskFileName, store.SecurityFileName} {
			if errors.Is(store.FoldDatabase(ctx, filepath.Join(dataDir, name)), store.ErrInUse) {
				return false
			}
		}
		return true
	})
}

func waitFree(ctx context.Context, wait, interval time.Duration, free func() bool) error {
	deadline := time.Now().Add(wait)
	for !free() && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("instance: wait for the data folder: %w", ctx.Err())
		case <-time.After(interval):
		}
	}
	return nil
}

func tryLockDataDir(dataDir string) (unlock func() error, err error) {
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

func serving(dataDir string) bool {
	process, found, err := ReadProcess(dataDir)
	if err != nil || !found {
		return false
	}
	_, err = proc.StartTime(process.PID)
	return !errors.Is(err, proc.ErrNotRunning)
}
