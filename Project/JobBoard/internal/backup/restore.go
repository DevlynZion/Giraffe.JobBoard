package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const stagingDirName = "restoring"

var (
	ErrNotABackup    = errors.New("not a complete backup")
	ErrOtherInstance = errors.New("the backup belongs to another instance: restore it into an empty data folder")
)

type Restore struct {
	DataDir    string
	Root       string
	AppVersion string
	StartEpoch func(ctx context.Context, st *store.Store, backup string) error
}

func (r Restore) Run(ctx context.Context, backup string) (path string, err error) {
	path, err = r.find(backup)
	if err != nil {
		return "", err
	}
	if _, err := verify(path); errors.Is(err, fs.ErrNotExist) || errors.Is(err, errMismatch) {
		return "", fmt.Errorf("backup: %s: %w: %w", path, ErrNotABackup, err)
	} else if err != nil {
		return "", fmt.Errorf("backup: read %s: %w", path, err)
	}
	if err := r.checkInstance(ctx, path); err != nil {
		return "", err
	}
	staging := filepath.Join(r.DataDir, stagingDirName)
	if err := os.RemoveAll(staging); err != nil {
		return "", fmt.Errorf("backup: clear the staging folder: %w", err)
	}
	defer func() {
		if rerr := os.RemoveAll(staging); rerr != nil && err == nil {
			err = fmt.Errorf("backup: %s is restored, but the staging folder could not be removed: %w", path, rerr)
		}
	}()
	names, err := r.stage(path, staging)
	if err != nil {
		return "", fmt.Errorf("backup: copy %s: %w", path, err)
	}
	if err := r.startEpoch(ctx, staging, names, filepath.Base(path)); err != nil {
		return "", err
	}
	return path, r.replace(ctx, staging, names)
}

func (r Restore) find(backup string) (string, error) {
	if kept := filepath.Join(r.Root, backup); folderName.MatchString(backup) {
		if _, err := os.Stat(kept); err == nil {
			return kept, nil
		}
	}
	path, err := filepath.Abs(backup)
	if err != nil {
		return "", fmt.Errorf("backup: %q: %w", backup, err)
	}
	if info, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("backup: %w", err)
	} else if !info.IsDir() {
		return "", fmt.Errorf("backup: %s: %w: give the backup's folder", path, ErrNotABackup)
	}
	return path, nil
}

func (r Restore) checkInstance(ctx context.Context, path string) error {
	restored, err := store.InspectCopy(ctx, path)
	if err != nil {
		return err
	}
	for _, name := range []string{store.TaskFileName, store.SecurityFileName} {
		if err := store.FoldDatabase(ctx, filepath.Join(r.DataDir, name)); err != nil && (name != store.TaskFileName || !errors.Is(err, store.ErrDamaged)) {
			return err
		}
	}
	current, err := store.InspectCopy(ctx, r.DataDir)
	if err == nil && current.InstanceUID != restored.InstanceUID {
		return ErrOtherInstance
	}
	return nil
}

func (r Restore) stage(path, staging string) ([]string, error) {
	names := []string{store.TaskFileName}
	if _, err := os.Stat(filepath.Join(r.DataDir, store.SecurityFileName)); errors.Is(err, fs.ErrNotExist) {
		names = []string{store.SecurityFileName, store.TaskFileName}
	} else if err != nil {
		return nil, err
	}
	if err := os.Mkdir(staging, folderMode); err != nil {
		return nil, err
	}
	if _, err := fsperm.OwnerOnlyDir(staging); err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := copyFile(path, staging, name); err != nil {
			return nil, err
		}
		if _, err := fsperm.OwnerOnlyFile(filepath.Join(staging, name)); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func (r Restore) startEpoch(ctx context.Context, staging string, names []string, backup string) error {
	securityDir := r.DataDir
	if len(names) > 1 {
		securityDir = staging
	}
	st, err := store.Open(ctx, securityDir, store.Options{AppVersion: r.AppVersion, TaskDir: staging})
	if err != nil {
		return err
	}
	return errors.Join(r.StartEpoch(ctx, st, backup), st.Close())
}

func (r Restore) replace(ctx context.Context, staging string, names []string) error {
	for _, name := range names {
		if err := store.FoldDatabase(ctx, filepath.Join(staging, name)); err != nil {
			return err
		}
		target := filepath.Join(r.DataDir, name)
		if err := store.FoldDatabase(ctx, target); err != nil && !errors.Is(err, store.ErrDamaged) {
			return err
		}
		if err := store.ReplaceDatabase(filepath.Join(staging, name), target); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(sourceDir, targetDir, name string) (err error) {
	source, err := os.OpenInRoot(sourceDir, name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	root, err := os.OpenRoot(targetDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	target, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, ownerFileMode)
	if err != nil {
		return err
	}
	_, werr := io.Copy(target, source)
	return errors.Join(werr, target.Sync(), target.Close())
}
