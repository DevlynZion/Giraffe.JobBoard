package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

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
