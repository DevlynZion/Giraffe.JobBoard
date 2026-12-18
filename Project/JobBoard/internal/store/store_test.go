package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"modernc.org/sqlite"
)

func migrationFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func openTest(t *testing.T, dir string, opts Options) *Store {
	t.Helper()
	if opts.TaskMigrations == nil {
		opts.TaskMigrations = fstest.MapFS{}
	}
	if opts.SecurityMigrations == nil {
		opts.SecurityMigrations = fstest.MapFS{}
	}
	s, err := Open(context.Background(), dir, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func pragmaText(t *testing.T, pool *sql.DB, name string) string {
	t.Helper()
	var value string
	if err := pool.QueryRowContext(context.Background(), "PRAGMA "+name).Scan(&value); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return value
}

func appliedVersions(t *testing.T, read func(context.Context, func(*Queries) error) error) []db.SchemaMigration {
	t.Helper()
	var rows []db.SchemaMigration
	err := read(context.Background(), func(q *Queries) error {
		var err error
		rows, err = q.ListSchemaMigrations(context.Background())
		return err
	})
	if err != nil {
		t.Fatalf("ListSchemaMigrations: %v", err)
	}
	return rows
}

func versionsOf(rows []db.SchemaMigration) []int64 {
	versions := make([]int64, 0, len(rows))
	for _, row := range rows {
		versions = append(versions, row.Version)
	}
	return versions
}

func TestOpenCreatesBothFilesWithPragmasAndPools(t *testing.T) {
	for _, tc := range []struct {
		name        string
		team        bool
		synchronous string
	}{
		{name: "solo", team: false, synchronous: "1"},
		{name: "team", team: true, synchronous: "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			s := openTest(t, dir, Options{TeamProfile: tc.team, AppVersion: "test"})
			for _, file := range []string{TaskFileName, SecurityFileName} {
				if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
					t.Fatalf("%s not created: %v", file, err)
				}
			}
			for _, database := range []*Database{s.Task, s.Security} {
				for role, pool := range map[string]*sql.DB{"writer": database.Writer, "reader": database.Reader} {
					if got := pragmaText(t, pool, "journal_mode"); got != "wal" {
						t.Errorf("%s %s journal_mode = %q, want wal", database.Name, role, got)
					}
					if got := pragmaText(t, pool, "foreign_keys"); got != "1" {
						t.Errorf("%s %s foreign_keys = %q, want 1", database.Name, role, got)
					}
					if got := pragmaText(t, pool, "busy_timeout"); got != "5000" {
						t.Errorf("%s %s busy_timeout = %q, want 5000", database.Name, role, got)
					}
					if got := pragmaText(t, pool, "synchronous"); got != tc.synchronous {
						t.Errorf("%s %s synchronous = %q, want %s", database.Name, role, got, tc.synchronous)
					}
				}
				if got := database.Writer.Stats().MaxOpenConnections; got != 1 {
					t.Errorf("%s writer max connections = %d, want 1", database.Name, got)
				}
				if got := database.Reader.Stats().MaxOpenConnections; got != ReaderPoolSize {
					t.Errorf("%s reader max connections = %d, want %d", database.Name, got, ReaderPoolSize)
				}
			}
		})
	}
}

func TestMigrationsApplyInOrderOnce(t *testing.T) {
	dir := t.TempDir()
	task := migrationFS(map[string]string{
		"0002_add_note.sql": "ALTER TABLE thing ADD COLUMN note TEXT;",
		"0001_thing.sql":    "CREATE TABLE thing (id INTEGER PRIMARY KEY) STRICT;",
	})
	security := migrationFS(map[string]string{
		"0001_event.sql": "CREATE TABLE event (id INTEGER PRIMARY KEY) STRICT;",
	})

	first := openTest(t, dir, Options{AppVersion: "1.0.0", TaskMigrations: task, SecurityMigrations: security})
	taskRows := appliedVersions(t, first.ReadTx)
	if got := versionsOf(taskRows); !slices.Equal(got, []int64{1, 2}) {
		t.Fatalf("task versions = %v, want [1 2]", got)
	}
	for _, row := range taskRows {
		if row.AppVersion != "1.0.0" || row.AppliedAt <= 0 {
			t.Errorf("row %+v: want app_version 1.0.0 and applied_at set", row)
		}
	}
	if got := versionsOf(appliedVersions(t, first.SecurityReadTx)); !slices.Equal(got, []int64{1}) {
		t.Fatalf("security versions = %v, want [1]", got)
	}
	if _, err := first.Task.Writer.Exec("INSERT INTO thing (id, note) VALUES (1, 'x')"); err != nil {
		t.Fatalf("migrated table unusable: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second := openTest(t, dir, Options{AppVersion: "1.1.0", TaskMigrations: task, SecurityMigrations: security})
	again := appliedVersions(t, second.ReadTx)
	if got := versionsOf(again); !slices.Equal(got, []int64{1, 2}) {
		t.Fatalf("after re-open versions = %v, want [1 2]", got)
	}
	for i := range again {
		if again[i] != taskRows[i] {
			t.Errorf("re-open changed row %+v to %+v", taskRows[i], again[i])
		}
	}
	if err := second.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	task["0003_more.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE more (id INTEGER PRIMARY KEY) STRICT;")}
	third := openTest(t, dir, Options{AppVersion: "1.2.0", TaskMigrations: task, SecurityMigrations: security})
	rows := appliedVersions(t, third.ReadTx)
	if got := versionsOf(rows); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Fatalf("versions = %v, want [1 2 3]", got)
	}
	if rows[2].AppVersion != "1.2.0" || rows[0].AppVersion != "1.0.0" {
		t.Errorf("app versions = %q, %q; want only 0003 recorded by 1.2.0", rows[0].AppVersion, rows[2].AppVersion)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	for _, tc := range []struct {
		name  string
		newer Options
		older Options
		want  SchemaTooNewError
	}{
		{
			name: "task",
			newer: Options{TaskMigrations: migrationFS(map[string]string{
				"0001_a.sql": "CREATE TABLE a (id INTEGER PRIMARY KEY);",
				"0002_b.sql": "CREATE TABLE b (id INTEGER PRIMARY KEY);",
			})},
			older: Options{TaskMigrations: migrationFS(map[string]string{
				"0001_a.sql": "CREATE TABLE a (id INTEGER PRIMARY KEY);",
			})},
			want: SchemaTooNewError{Database: "task", Version: 2, KnownVersion: 1},
		},
		{
			name: "security",
			newer: Options{SecurityMigrations: migrationFS(map[string]string{
				"0001_a.sql": "CREATE TABLE a (id INTEGER PRIMARY KEY);",
			})},
			older: Options{},
			want:  SchemaTooNewError{Database: "security", Version: 1, KnownVersion: 0},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, tc.newer)
			if err := s.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			opts := tc.older
			if opts.TaskMigrations == nil {
				opts.TaskMigrations = fstest.MapFS{}
			}
			if opts.SecurityMigrations == nil {
				opts.SecurityMigrations = fstest.MapFS{}
			}
			_, err := Open(context.Background(), dir, opts)
			if !errors.Is(err, ErrSchemaTooNew) {
				t.Fatalf("Open error = %v, want ErrSchemaTooNew", err)
			}
			var tooNew *SchemaTooNewError
			if !errors.As(err, &tooNew) {
				t.Fatalf("Open error %T is not *SchemaTooNewError", err)
			}
			if *tooNew != tc.want {
				t.Errorf("error = %+v, want %+v", *tooNew, tc.want)
			}
		})
	}
}

func TestFailedMigrationRollsBackAndKeepsEarlierOnes(t *testing.T) {
	dir := t.TempDir()
	_, err := Open(context.Background(), dir, Options{
		TaskMigrations: migrationFS(map[string]string{
			"0001_ok.sql":     "CREATE TABLE ok (id INTEGER PRIMARY KEY);",
			"0002_broken.sql": "CREATE TABLE half (id INTEGER PRIMARY KEY); THIS IS NOT SQL;",
		}),
		SecurityMigrations: fstest.MapFS{},
	})
	if err == nil {
		t.Fatal("Open succeeded with a broken migration")
	}
	s := openTest(t, dir, Options{TaskMigrations: migrationFS(map[string]string{
		"0001_ok.sql": "CREATE TABLE ok (id INTEGER PRIMARY KEY);",
	})})
	if got := versionsOf(appliedVersions(t, s.ReadTx)); !slices.Equal(got, []int64{1}) {
		t.Fatalf("versions = %v, want [1]", got)
	}
	var count int
	if err := s.Task.Reader.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'half'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Error("table from the failed migration was kept")
	}
}

func TestLoadMigrationsRejectsBadFiles(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"bad name":          {"1_short.sql": ""},
		"duplicate version": {"0001_a.sql": "", "0001_b.sql": ""},
		"version zero":      {"0000_zero.sql": ""},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadMigrations(migrationFS(files)); err == nil {
				t.Fatal("loadMigrations accepted the files")
			}
		})
	}
}

func insertVersion(ctx context.Context, q *Queries, version int64) error {
	return q.InsertSchemaMigration(ctx, db.InsertSchemaMigrationParams{Version: version, AppliedAt: 1, AppVersion: "tx-test"})
}

func TestWriteTxCommits(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	if err := s.WriteTx(ctx, func(q *Queries) error { return insertVersion(ctx, q, 100) }); err != nil {
		t.Fatalf("WriteTx: %v", err)
	}
	if got := versionsOf(appliedVersions(t, s.ReadTx)); !slices.Equal(got, []int64{100}) {
		t.Fatalf("versions = %v, want [100]", got)
	}
	if got := versionsOf(appliedVersions(t, s.SecurityReadTx)); len(got) != 0 {
		t.Fatalf("security versions = %v, want none", got)
	}
}

func TestWriteTxRollsBackOnError(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	boom := errors.New("boom")
	err := s.WriteTx(ctx, func(q *Queries) error {
		if err := insertVersion(ctx, q, 100); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("WriteTx error = %v, want boom", err)
	}
	if got := versionsOf(appliedVersions(t, s.ReadTx)); len(got) != 0 {
		t.Fatalf("versions = %v, want none after rollback", got)
	}
}

func TestWriteTxRollsBackOnPanic(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic was swallowed")
			}
		}()
		_ = s.WriteTx(ctx, func(q *Queries) error {
			if err := insertVersion(ctx, q, 100); err != nil {
				return err
			}
			panic("boom")
		})
	}()
	if got := versionsOf(appliedVersions(t, s.ReadTx)); len(got) != 0 {
		t.Fatalf("versions = %v, want none after panic", got)
	}
	done := make(chan error, 1)
	go func() { done <- s.WriteTx(ctx, func(q *Queries) error { return insertVersion(ctx, q, 101) }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WriteTx after panic: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("writer connection was not released after a panic")
	}
}

func TestConcurrentWriteTxAreSerialised(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	const writers = 20
	var active, overlaps atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.WriteTx(ctx, func(q *Queries) error {
				if active.Add(1) > 1 {
					overlaps.Add(1)
				}
				defer active.Add(-1)
				highest, err := q.HighestSchemaVersion(ctx)
				if err != nil {
					return err
				}
				time.Sleep(2 * time.Millisecond)
				return insertVersion(ctx, q, highest+1)
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("WriteTx: %v", err)
		}
	}
	if n := overlaps.Load(); n != 0 {
		t.Fatalf("%d write transactions overlapped", n)
	}
	rows := appliedVersions(t, s.ReadTx)
	if len(rows) != writers || rows[len(rows)-1].Version != writers {
		t.Fatalf("versions = %v, want 1..%d", versionsOf(rows), writers)
	}
}

func TestSecurityWriteTxWritesOnlySecurityStore(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	if err := s.SecurityWriteTx(ctx, func(q *Queries) error { return insertVersion(ctx, q, 100) }); err != nil {
		t.Fatalf("SecurityWriteTx: %v", err)
	}
	if got := versionsOf(appliedVersions(t, s.SecurityReadTx)); !slices.Equal(got, []int64{100}) {
		t.Fatalf("security versions = %v, want [100]", got)
	}
	if got := versionsOf(appliedVersions(t, s.ReadTx)); len(got) != 0 {
		t.Fatalf("task versions = %v, want none", got)
	}
}

func TestEmbeddedMigrationsLoad(t *testing.T) {
	if _, err := loadMigrations(embeddedTaskMigrations()); err != nil {
		t.Fatalf("task: %v", err)
	}
	if _, err := loadMigrations(embeddedSecurityMigrations()); err != nil {
		t.Fatalf("security: %v", err)
	}
}

func TestReadTxCannotWrite(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	for name, read := range map[string]func(context.Context, func(*Queries) error) error{"task": s.ReadTx, "security": s.SecurityReadTx} {
		if err := read(ctx, func(q *Queries) error { return insertVersion(ctx, q, 100) }); err == nil {
			t.Errorf("%s ReadTx allowed a write", name)
		}
	}
	if got := versionsOf(appliedVersions(t, s.ReadTx)); len(got) != 0 {
		t.Fatalf("versions = %v, want none", got)
	}
}

const sqliteBusy = 5

func TestWriteTxTakesWriteLockAtBegin(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	other := sql.OpenDB(connector{dsn: s.Task.Path + "?_pragma=busy_timeout(50)", driver: &sqlite.Driver{}})
	t.Cleanup(func() { _ = other.Close() })
	conn, err := other.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	err = s.WriteTx(ctx, func(*Queries) error {
		_, beginErr := conn.ExecContext(ctx, "BEGIN IMMEDIATE")
		if beginErr == nil {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
			t.Error("second BEGIN IMMEDIATE succeeded while WriteTx was open")
			return nil
		}
		var sqliteErr *sqlite.Error
		if !errors.As(beginErr, &sqliteErr) || sqliteErr.Code()&0xff != sqliteBusy {
			t.Errorf("second BEGIN IMMEDIATE error = %v, want SQLITE_BUSY", beginErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WriteTx: %v", err)
	}
}

func TestConcurrentOpensApplyEachMigrationOnce(t *testing.T) {
	dir := t.TempDir()
	task := migrationFS(map[string]string{
		"0001_a.sql": "CREATE TABLE a (id INTEGER PRIMARY KEY);",
		"0002_b.sql": "CREATE TABLE b (id INTEGER PRIMARY KEY);",
		"0003_c.sql": "CREATE TABLE c (id INTEGER PRIMARY KEY);",
	})
	if err := openTest(t, dir, Options{}).Close(); err != nil {
		t.Fatal(err)
	}
	const opens = 4
	stores := make(chan *Store, opens)
	errs := make(chan error, opens)
	var wg sync.WaitGroup
	for range opens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(context.Background(), dir, Options{TaskMigrations: task, SecurityMigrations: fstest.MapFS{}})
			if err != nil {
				errs <- err
				return
			}
			stores <- s
		}()
	}
	wg.Wait()
	close(stores)
	close(errs)
	for err := range errs {
		t.Errorf("concurrent Open: %v", err)
	}
	var last *Store
	for s := range stores {
		t.Cleanup(func() { _ = s.Close() })
		last = s
	}
	if last == nil {
		t.Fatal("no Open succeeded")
	}
	if got := versionsOf(appliedVersions(t, last.ReadTx)); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Fatalf("versions = %v, want [1 2 3]", got)
	}
}
