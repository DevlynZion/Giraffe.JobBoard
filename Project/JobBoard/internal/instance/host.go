package instance

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type HostStatus struct {
	DataDir     string
	UID         string
	Name        string
	Address     string
	Profile     string
	Epoch       int64
	Maintenance bool
	InUse       bool
	Serving     bool
	LastBackup  *backup.Backup
}

func Inspect(ctx context.Context, dataDir, appVersion string) (HostStatus, error) {
	dataDir, err := existingDataDir(dataDir)
	if err != nil {
		return HostStatus{}, err
	}
	if neverUsed(dataDir) {
		return readHost(ctx, dataDir, appVersion)
	}
	unlock, err := probeDataDir(ctx, dataDir)
	if errors.Is(err, ErrRunning) {
		return inspectInUse(ctx, dataDir, appVersion)
	}
	if err != nil {
		return HostStatus{}, err
	}
	out, err := readHost(ctx, dataDir, appVersion)
	if err := errors.Join(err, unlock()); err != nil {
		return HostStatus{}, err
	}
	return out, nil
}

func neverUsed(dataDir string) bool {
	for _, name := range []string{LockFileName, store.TaskFileName} {
		if _, err := os.Stat(filepath.Join(dataDir, name)); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

func inspectInUse(ctx context.Context, dataDir, appVersion string) (HostStatus, error) {
	if serving(dataDir) {
		out, err := readHost(ctx, dataDir, appVersion)
		if err != nil {
			return HostStatus{}, err
		}
		out.InUse, out.Serving = true, true
		return out, nil
	}
	file, _, err := ReadFile(dataDir)
	if err != nil {
		return HostStatus{}, err
	}
	return HostStatus{DataDir: dataDir, Address: hostAddress(file.Listen), InUse: true}, nil
}

func readHost(ctx context.Context, dataDir, appVersion string) (out HostStatus, err error) {
	err = onHost(ctx, dataDir, appVersion, func(st *store.Store, file File, backups *backup.Service) error {
		status, err := instancesvc.NewMaintenance(st, nil, nil).Status(ctx)
		if err != nil {
			return err
		}
		out = HostStatus{
			DataDir: dataDir, UID: status.InstanceUID, Name: status.Name, Address: hostAddress(file.Listen),
			Profile: status.Profile, Maintenance: status.Maintenance,
		}
		err = st.ReadTx(ctx, func(q *store.Queries) error {
			identity, err := q.GetInstanceIdentity(ctx)
			out.Epoch = identity.Epoch
			return err
		})
		if err != nil {
			return fmt.Errorf("instance: read the epoch: %w", err)
		}
		last, found, err := backups.Latest(ctx)
		if found {
			out.LastBackup = &last
		}
		return err
	})
	return out, err
}

func TakeBackup(ctx context.Context, dataDir, appVersion string) (taken backup.Backup, err error) {
	dataDir, err = existingDataDir(dataDir)
	if err != nil {
		return backup.Backup{}, err
	}
	unlock, err := lockDataDir(ctx, dataDir)
	if err != nil {
		return backup.Backup{}, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	err = onHost(ctx, dataDir, appVersion, func(st *store.Store, _ File, backups *backup.Service) error {
		maintenance := instancesvc.NewMaintenance(st, nil, nil)
		if _, err := maintenance.Status(ctx); err != nil {
			return err
		}
		if err := maintenance.CheckWritable(ctx); err != nil {
			return err
		}
		var err error
		taken, err = backups.CreateOnHost(ctx)
		return err
	})
	return taken, err
}

func onHost(ctx context.Context, dataDir, appVersion string, use func(*store.Store, File, *backup.Service) error) (err error) {
	st, err := store.Open(ctx, dataDir, store.Options{AppVersion: appVersion, ExistingOnly: true})
	if err != nil {
		return fmt.Errorf("instance: open data folder %q: %w", dataDir, err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("instance: close stores: %w", cerr)
		}
	}()
	file, _, err := ReadFile(dataDir)
	if err != nil {
		return err
	}
	paths, err := instancePaths(dataDir, file)
	if err != nil {
		return err
	}
	backups := backup.New(st, write.New(st, time.Now), nil, dataDir, paths.Backups)
	backups.Logger = slog.New(slog.DiscardHandler)
	return use(st, file, backups)
}

func existingDataDir(dataDir string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", ErrNoDataDir
	}
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("instance: data folder: %w", err)
	}
	if _, err := os.Stat(dataDir); err != nil {
		return "", fmt.Errorf("instance: data folder: %w", err)
	}
	if err := refuseBackupFolder(dataDir); err != nil {
		return "", err
	}
	return dataDir, nil
}

func refuseBackupFolder(dir string) error {
	for _, name := range []string{store.TaskFileName, backup.SumsFileName} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return nil
		}
	}
	return fmt.Errorf("%w (%s); to use it, restore it into an instance: jobboard server restore \"%s\"", ErrBackupFolder, dir, dir)
}

func hostAddress(listen Listen) string {
	host, port := listen.Host, listen.Port
	if host == "" {
		host = DefaultHost
	}
	if port == 0 {
		port = DefaultPort
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}
