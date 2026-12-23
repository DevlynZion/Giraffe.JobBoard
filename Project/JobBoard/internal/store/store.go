package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"modernc.org/sqlite"
)

const (
	TaskFileName     = "jobboard.db"
	SecurityFileName = "security.db"
	ReaderPoolSize   = 4
	BusyTimeoutMS    = 5000
)

type Options struct {
	TeamProfile        bool
	TaskDir            string
	AppVersion         string
	TaskMigrations     fs.FS
	SecurityMigrations fs.FS
	ExistingOnly       bool
	BeforeUpgrade      func(ctx context.Context) error
}

type Database struct {
	Name   string
	Path   string
	Writer *sql.DB
	Reader *sql.DB
	writes writeProgress
}

type Store struct {
	Task     *Database
	Security *Database
}

func Open(ctx context.Context, dataDir string, opts Options) (*Store, error) {
	if opts.ExistingOnly {
		if err := requireDatabases(dataDir); err != nil {
			return nil, err
		}
	} else if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create data folder: %w", err)
	}
	taskMigrations, securityMigrations, err := migrationSources(opts)
	if err != nil {
		return nil, err
	}
	taskDir := opts.TaskDir
	if taskDir == "" {
		taskDir = dataDir
	}
	task, taskPlan, err := openWriter(ctx, "task", filepath.Join(taskDir, TaskFileName), opts, taskMigrations)
	if err != nil {
		return nil, err
	}
	security, securityPlan, err := openWriter(ctx, "security", filepath.Join(dataDir, SecurityFileName), opts, securityMigrations)
	if err != nil {
		return nil, errors.Join(err, task.Close())
	}
	st := &Store{Task: task, Security: security}
	if err := st.prepare(ctx, opts, taskPlan, securityPlan); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	return st, nil
}

func (s *Store) prepare(ctx context.Context, opts Options, task, security migrationPlan) error {
	if err := preUpgrade(ctx, s.Task.Writer, opts, task, security); err != nil {
		return err
	}
	if err := s.Task.prepare(ctx, opts, task); err != nil {
		return err
	}
	return s.Security.prepare(ctx, opts, security)
}

func (d *Database) prepare(ctx context.Context, opts Options, plan migrationPlan) error {
	if err := migrate(ctx, d.Writer, d.Name, opts.AppVersion, plan.pending); err != nil {
		return err
	}
	reader, err := openPool(ctx, dataSourceName(d.Path, opts.TeamProfile, false), ReaderPoolSize)
	if err != nil {
		return fmt.Errorf("store: open %s reader: %w", d.Name, err)
	}
	d.Reader = reader
	return nil
}

func requireDatabases(dataDir string) error {
	for _, name := range []string{TaskFileName, SecurityFileName} {
		_, err := os.Stat(filepath.Join(dataDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s is missing", ErrNoStores, name)
		}
		if err != nil {
			return fmt.Errorf("store: %w", err)
		}
	}
	return nil
}

func (s *Store) Close() error {
	return errors.Join(s.Task.Close(), s.Security.Close())
}

func (d *Database) Close() error {
	d.writes.close()
	if d.Reader == nil {
		return d.Writer.Close()
	}
	return errors.Join(d.Reader.Close(), d.Writer.Close())
}

func migrationSources(opts Options) ([]migration, []migration, error) {
	taskFS, securityFS := opts.TaskMigrations, opts.SecurityMigrations
	if taskFS == nil {
		taskFS = embeddedTaskMigrations()
	}
	if securityFS == nil {
		securityFS = embeddedSecurityMigrations()
	}
	task, err := loadMigrations(taskFS)
	if err != nil {
		return nil, nil, fmt.Errorf("store: task migrations: %w", err)
	}
	security, err := loadMigrations(securityFS)
	if err != nil {
		return nil, nil, fmt.Errorf("store: security migrations: %w", err)
	}
	return task, security, nil
}

func openWriter(ctx context.Context, name, path string, opts Options, migrations []migration) (*Database, migrationPlan, error) {
	writer, err := openPool(ctx, dataSourceName(path, opts.TeamProfile, true), 1)
	if err != nil {
		return nil, migrationPlan{}, fmt.Errorf("store: open %s writer: %w", name, err)
	}
	plan, err := planMigrations(ctx, writer, name, migrations)
	if err == nil && opts.ExistingOnly && len(plan.pending) > 0 {
		err = fmt.Errorf("store: %s: %w", name, ErrSchemaTooOld)
	}
	if err != nil {
		return nil, migrationPlan{}, errors.Join(err, writer.Close())
	}
	return &Database{Name: name, Path: path, Writer: writer}, plan, nil
}

func openPool(ctx context.Context, dsn string, size int) (*sql.DB, error) {
	pool := sql.OpenDB(connector{dsn: dsn, driver: &sqlite.Driver{}})
	pool.SetMaxOpenConns(size)
	pool.SetMaxIdleConns(size)
	pool.SetConnMaxLifetime(0)
	pool.SetConnMaxIdleTime(0)
	if err := pool.PingContext(ctx); err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	return pool, nil
}

func dataSourceName(path string, teamProfile, writer bool) string {
	synchronous := "NORMAL"
	if teamProfile {
		synchronous = "FULL"
	}
	query := url.Values{}
	query.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", BusyTimeoutMS))
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "synchronous("+synchronous+")")
	if writer {
		query.Set("_txlock", "immediate")
	} else {
		query.Add("_pragma", "query_only(1)")
	}
	return path + "?" + query.Encode()
}

type connector struct {
	dsn    string
	driver driver.Driver
}

func (c connector) Connect(context.Context) (driver.Conn, error) {
	return c.driver.Open(c.dsn)
}

func (c connector) Driver() driver.Driver {
	return c.driver
}
