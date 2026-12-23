package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	ErrInUse   = errors.New("the database is in use")
	ErrDamaged = errors.New("the database is damaged")
)

func FoldDatabase(ctx context.Context, path string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	query := url.Values{}
	query.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", BusyTimeoutMS))
	pool, err := openPool(ctx, path+"?"+query.Encode(), 1)
	if err == nil {
		_, err = pool.ExecContext(ctx, "PRAGMA journal_mode = DELETE")
		err = errors.Join(err, pool.Close())
	}
	switch code := sqliteCode(err); {
	case err == nil:
		return nil
	case code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED:
		return fmt.Errorf("store: %s: %w", path, ErrInUse)
	case code == sqlite3.SQLITE_CORRUPT || code == sqlite3.SQLITE_NOTADB:
		return fmt.Errorf("store: %s: %w", path, ErrDamaged)
	default:
		return fmt.Errorf("store: fold %s: %w", path, err)
	}
}

func ReplaceDatabase(source, target string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(target + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: %w", err)
		}
	}
	if err := os.Rename(source, target); err != nil {
		return fmt.Errorf("store: %w", err)
	}
	return nil
}

func sqliteCode(err error) int {
	var failed *sqlite.Error
	if !errors.As(err, &failed) {
		return 0
	}
	return failed.Code() & 0xff
}
