package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type CopyInfo struct {
	InstanceUID   string
	Epoch         int64
	SchemaVersion int64
}

func InspectCopy(ctx context.Context, dir string) (info CopyInfo, err error) {
	pool, err := openPool(ctx, immutableSource(filepath.Join(dir, TaskFileName)), 1)
	if err != nil {
		return CopyInfo{}, fmt.Errorf("store: open the copy in %s: %w", dir, err)
	}
	defer func() { err = errors.Join(err, pool.Close()) }()
	q := db.New(pool)
	version, err := q.HighestSchemaVersion(ctx)
	if err != nil {
		return CopyInfo{}, fmt.Errorf("store: read the copy in %s: %w", dir, err)
	}
	identity, err := q.GetInstanceIdentity(ctx)
	if err != nil {
		return CopyInfo{}, fmt.Errorf("store: read the copy in %s: %w", dir, err)
	}
	return CopyInfo{InstanceUID: identity.InstanceUid, Epoch: identity.Epoch, SchemaVersion: version}, nil
}

func immutableSource(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	source := url.URL{Scheme: "file", Path: path, RawQuery: "immutable=1&mode=ro"}
	return source.String()
}

func CopyDatabases(ctx context.Context, dataDir, targetDir string) error {
	if err := requireDatabases(dataDir); err != nil {
		return err
	}
	for _, name := range []string{TaskFileName, SecurityFileName} {
		if err := copyDatabase(ctx, filepath.Join(dataDir, name), filepath.Join(targetDir, name)); err != nil {
			return fmt.Errorf("store: copy %s: %w", name, err)
		}
	}
	return nil
}

func copyDatabase(ctx context.Context, source, target string) error {
	pool, err := openPool(ctx, dataSourceName(source, false, true), 1)
	if err != nil {
		return err
	}
	_, err = pool.ExecContext(ctx, "VACUUM INTO ?", target)
	return errors.Join(err, pool.Close())
}
