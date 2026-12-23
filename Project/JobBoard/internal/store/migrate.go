package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

//go:generate go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate
//go:generate go run ./gen/stripsource db

//go:embed all:migrations
var migrationFiles embed.FS

//go:embed schema/schema_migration.sql
var schemaMigrationDDL string

var (
	ErrSchemaTooNew = errors.New("database schema is newer than this jobboard version")
	ErrSchemaTooOld = errors.New("database schema is older than this jobboard version: start the instance with this version once to upgrade it")
	ErrNoStores     = errors.New("not an instance data folder")
)

type SchemaTooNewError struct {
	Database     string
	Version      int64
	KnownVersion int64
}

func (e *SchemaTooNewError) Error() string {
	return fmt.Sprintf("%s database is at schema version %d, but this jobboard knows only up to %d: upgrade jobboard or restore a backup", e.Database, e.Version, e.KnownVersion)
}

func (e *SchemaTooNewError) Unwrap() error {
	return ErrSchemaTooNew
}

type migration struct {
	Version int64
	Name    string
	SQL     string
}

var migrationFileName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

func embeddedTaskMigrations() fs.FS {
	return mustSub(migrationFiles, "migrations/task")
}

func embeddedSecurityMigrations() fs.FS {
	return mustSub(migrationFiles, "migrations/security")
}

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var migrations []migration
	seen := map[int64]string{}
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".sql" {
			continue
		}
		match := migrationFileName.FindStringSubmatch(entry.Name())
		if match == nil {
			return nil, fmt.Errorf("migration file %q is not named NNNN_name.sql", entry.Name())
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("migration file %q: %w", entry.Name(), err)
		}
		if version < 1 {
			return nil, fmt.Errorf("migration file %q: versions start at 0001", entry.Name())
		}
		if other, ok := seen[version]; ok {
			return nil, fmt.Errorf("migration files %q and %q share version %d", other, entry.Name(), version)
		}
		seen[version] = entry.Name()
		body, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, err
		}
		migrations = append(migrations, migration{Version: version, Name: match[2], SQL: string(body)})
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	return migrations, nil
}

type migrationPlan struct {
	current int64
	pending []migration
}

func planMigrations(ctx context.Context, writer *sql.DB, name string, migrations []migration) (migrationPlan, error) {
	if _, err := writer.ExecContext(ctx, schemaMigrationDDL); err != nil {
		return migrationPlan{}, fmt.Errorf("store: create %s schema_migration: %w", name, err)
	}
	current, err := db.New(writer).HighestSchemaVersion(ctx)
	if err != nil {
		return migrationPlan{}, fmt.Errorf("store: read %s schema version: %w", name, err)
	}
	var known int64
	if len(migrations) > 0 {
		known = migrations[len(migrations)-1].Version
	}
	if current > known {
		return migrationPlan{}, &SchemaTooNewError{Database: name, Version: current, KnownVersion: known}
	}
	plan := migrationPlan{current: current}
	for _, m := range migrations {
		if m.Version > current {
			plan.pending = append(plan.pending, m)
		}
	}
	return plan, nil
}

func preUpgrade(ctx context.Context, writer *sql.DB, opts Options, task, security migrationPlan) error {
	if len(task.pending) == 0 && len(security.pending) == 0 || opts.BeforeUpgrade == nil {
		return nil
	}
	unused, err := neverStarted(ctx, writer, task, security)
	if err != nil || unused {
		return err
	}
	if err := opts.BeforeUpgrade(ctx); err != nil {
		return fmt.Errorf("store: before the upgrade: %w", err)
	}
	return nil
}

func neverStarted(ctx context.Context, writer *sql.DB, task, security migrationPlan) (bool, error) {
	if task.current == 0 {
		return security.current == 0, nil
	}
	_, err := db.New(writer).GetInstanceIdentity(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: read the instance: %w", err)
	}
	return false, nil
}

func migrate(ctx context.Context, writer *sql.DB, name, appVersion string, pending []migration) error {
	for _, m := range pending {
		if err := applyMigration(ctx, writer, appVersion, m); err != nil {
			return fmt.Errorf("store: %s migration %04d_%s: %w", name, m.Version, m.Name, err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, writer *sql.DB, appVersion string, m migration) error {
	return withTx(ctx, writer, nil, func(tx *sql.Tx) error {
		q := db.New(tx)
		current, err := q.HighestSchemaVersion(ctx)
		if err != nil {
			return err
		}
		if current >= m.Version {
			return nil
		}
		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			return err
		}
		return q.InsertSchemaMigration(ctx, db.InsertSchemaMigrationParams{
			Version:    m.Version,
			AppliedAt:  time.Now().UnixMilli(),
			AppVersion: appVersion,
		})
	})
}
