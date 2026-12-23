package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestCopyDatabasesWhileAWriteIsOpen(t *testing.T) {
	ctx := context.Background()
	thing := migrationFS(map[string]string{"0001_thing.sql": "CREATE TABLE thing (id INTEGER PRIMARY KEY) STRICT;"})
	dir, target := t.TempDir(), t.TempDir()
	s := openTest(t, dir, Options{TaskMigrations: thing, SecurityMigrations: thing})
	for _, d := range []*Database{s.Task, s.Security} {
		if _, err := d.Writer.Exec("INSERT INTO thing (id) VALUES (1)"); err != nil {
			t.Fatal(err)
		}
	}
	err := withTx(ctx, s.Task.Writer, nil, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO thing (id) VALUES (2)"); err != nil {
			return err
		}
		return CopyDatabases(ctx, dir, target)
	})
	if err != nil {
		t.Fatalf("copy during an open write: %v", err)
	}
	copied, err := Open(ctx, target, Options{ExistingOnly: true, TaskMigrations: thing, SecurityMigrations: thing})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copied.Close() }()
	for _, d := range []*Database{copied.Task, copied.Security} {
		var n int
		if err := d.Reader.QueryRow("SELECT count(*) FROM thing").Scan(&n); err != nil || n != 1 {
			t.Errorf("%s copy holds %d rows (%v), want only the committed one", d.Name, n, err)
		}
	}
}

func TestCopyDatabasesNeedsBothFiles(t *testing.T) {
	if err := CopyDatabases(context.Background(), t.TempDir(), t.TempDir()); !errors.Is(err, ErrNoStores) {
		t.Errorf("err = %v, want ErrNoStores", err)
	}
}

func TestInspectCopyReadsAnyPath(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "50% off #1 & more")
	s, err := Open(ctx, filepath.Join(t.TempDir(), "source"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if _, err := s.Task.Writer.Exec("INSERT INTO instance (id, instance_uid, name, profile, epoch, clock_saved_at, created_at) VALUES (1, 'uid', 'x', 'solo', 4, 1, 1)"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := CopyDatabases(ctx, filepath.Dir(s.Task.Path), dir); err != nil {
		t.Fatal(err)
	}
	info, err := InspectCopy(ctx, dir)
	if err != nil || info.InstanceUID != "uid" || info.Epoch != 4 || info.SchemaVersion < 1 {
		t.Errorf("InspectCopy = %+v, %v", info, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Errorf("the copy's folder has %d files (%v), want 2", len(entries), err)
	}
	if _, err := InspectCopy(ctx, t.TempDir()); err == nil {
		t.Error("a missing copy was read")
	}
}

func TestBeforeUpgradeRunsOnceBeforeAnyPendingMigration(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "inst")
	one := map[string]string{"0001_a.sql": "CREATE TABLE instance (id INTEGER PRIMARY KEY, instance_uid TEXT, epoch INTEGER);"}
	two := map[string]string{"0001_a.sql": one["0001_a.sql"], "0002_b.sql": "CREATE TABLE b (id INTEGER PRIMARY KEY);"}
	calls := 0
	open := func(task, security map[string]string, hookErr error) error {
		s, err := Open(ctx, dir, Options{
			TaskMigrations:     migrationFS(task),
			SecurityMigrations: migrationFS(security),
			BeforeUpgrade: func(context.Context) error {
				calls++
				return hookErr
			},
		})
		if err != nil {
			return err
		}
		return s.Close()
	}
	step := func(name string, task, security map[string]string, want int) {
		t.Helper()
		calls = 0
		if err := open(task, security, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if calls != want {
			t.Errorf("%s: hook calls = %d, want %d", name, calls, want)
		}
	}
	step("new stores", one, one, 0)
	step("nothing pending", one, one, 0)
	step("a first start that stopped early", two, one, 0)
	dir = filepath.Join(t.TempDir(), "used")
	step("new stores again", one, one, 0)
	used := openTest(t, dir, Options{TaskMigrations: migrationFS(one), SecurityMigrations: migrationFS(one)})
	if _, err := used.Task.Writer.Exec("INSERT INTO instance (id, instance_uid, epoch) VALUES (1, 'uid', 1)"); err != nil {
		t.Fatal(err)
	}
	_ = used.Close()

	down := errors.New("disk full")
	if err := open(two, two, down); !errors.Is(err, down) {
		t.Fatalf("a failed hook: %v", err)
	}
	s := openTest(t, dir, Options{TaskMigrations: migrationFS(one), SecurityMigrations: migrationFS(one)})
	if got := versionsOf(appliedVersions(t, s.ReadTx)); len(got) != 1 {
		t.Errorf("a failed hook still migrated: %v", got)
	}
	_ = s.Close()

	step("only the security store pending", one, two, 1)
	step("only the task store pending", two, two, 1)
	if _, err := Open(ctx, dir, Options{TaskMigrations: fstest.MapFS{}, SecurityMigrations: migrationFS(two)}); !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("newer schema: %v", err)
	}
}
