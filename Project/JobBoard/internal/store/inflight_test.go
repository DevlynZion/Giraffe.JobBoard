package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
	"modernc.org/sqlite/vfs"
)

func nothing(*Queries) error { return nil }

var errBrokenDisk = errors.New("the disk is broken")

type faultyDisk struct {
	root   *os.Root
	reads  atomic.Bool
	writes atomic.Bool
	syncs  atomic.Bool
}

func (d *faultyDisk) Open(name string, flags vfs.OpenFlag) (vfs.File, vfs.OpenFlag, error) {
	mode := os.O_RDWR
	if flags&vfs.OpenCreate != 0 {
		mode |= os.O_CREATE
	}
	file, err := d.root.OpenFile(name, mode, 0o600)
	if err != nil {
		return nil, 0, err
	}
	return faultyFile{File: file, disk: d}, flags, nil
}

func (d *faultyDisk) Delete(name string, _ bool) error { return d.root.Remove(name) }

func (d *faultyDisk) Access(name string, _ vfs.AccessFlag) (bool, error) {
	_, err := d.root.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (d *faultyDisk) FullPathname(name string) (string, error) { return name, nil }

type faultyFile struct {
	*os.File
	disk *faultyDisk
}

func (f faultyFile) ReadAt(p []byte, off int64) (int, error) {
	if f.disk.reads.Load() {
		return 0, errBrokenDisk
	}
	return f.File.ReadAt(p, off)
}

func (f faultyFile) WriteAt(p []byte, off int64) (int, error) {
	if f.disk.writes.Load() {
		return 0, vfs.ErrFull
	}
	return f.File.WriteAt(p, off)
}

func (f faultyFile) Sync(vfs.SyncFlag) error {
	if f.disk.syncs.Load() {
		return errBrokenDisk
	}
	return f.File.Sync()
}

func (f faultyFile) Size() (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func openOnFaultyDisk(t *testing.T) (*Database, *faultyDisk) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	disk := &faultyDisk{root: root}
	name, registered, err := vfs.Register(disk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registered.Close() })
	pool, err := openPool(context.Background(), "file:faulty.db?_txlock=immediate&vfs="+name, 1)
	if err != nil {
		t.Fatal(err)
	}
	d := &Database{Name: "faulty", Writer: pool}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := pool.Exec("CREATE TABLE schema_migration (version INTEGER PRIMARY KEY, applied_at INTEGER, app_version TEXT)"); err != nil {
		t.Fatal(err)
	}
	return d, disk
}

func TestStorageFailuresCountWhereverTheyHappen(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		code    int
		blocked bool
		write   func(d *Database, disk *faultyDisk) error
	}{
		{"an I/O error at begin", sqlite3.SQLITE_IOERR_READ, true, func(d *Database, disk *faultyDisk) error {
			disk.reads.Store(true)
			return d.write(ctx, nothing)
		}},
		{"a full disk in a statement, wrapped", sqlite3.SQLITE_FULL, false, func(d *Database, _ *faultyDisk) error {
			if _, err := d.Writer.Exec("PRAGMA max_page_count = 1"); err != nil {
				return err
			}
			return d.write(ctx, func(q *Queries) error {
				for version := range int64(1000) {
					if err := insertVersion(ctx, q, version); err != nil {
						return fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", err))
					}
				}
				return nil
			})
		}},
		{"an I/O error at commit", sqlite3.SQLITE_IOERR_FSYNC, true, func(d *Database, disk *faultyDisk) error {
			return d.write(ctx, func(q *Queries) error {
				err := insertVersion(ctx, q, 1)
				disk.syncs.Store(true)
				return err
			})
		}},
		{"a full disk at commit", sqlite3.SQLITE_FULL, true, func(d *Database, disk *faultyDisk) error {
			return d.write(ctx, func(q *Queries) error {
				err := insertVersion(ctx, q, 1)
				disk.writes.Store(true)
				return err
			})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, disk := openOnFaultyDisk(t)
			before := time.Now()
			err := c.write(d, disk)
			var failed *sqlite.Error
			if !errors.As(err, &failed) || failed.Code() != c.code {
				t.Fatalf("error = %v, want code %d", err, c.code)
			}
			if at := d.writes.lastStorageFailure(); at.Before(before) || at.After(time.Now()) {
				t.Errorf("last storage failure = %v, want just now", at)
			}
			if blocked := d.writes.longest(time.Now().Add(time.Hour)) != 0; blocked != c.blocked {
				t.Errorf("blocked = %v, want %v", blocked, c.blocked)
			}
		})
	}
}

func TestLastStorageFailureIsTheLatestOfBothStores(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	if at := s.LastStorageFailure(); !at.IsZero() {
		t.Fatalf("a new store failed at %v", at)
	}
	s.Security.writes.storageFailed()
	security := s.LastStorageFailure()
	if security.IsZero() {
		t.Fatal("a failure of the security store is not reported")
	}
	time.Sleep(20 * time.Millisecond)
	s.Task.writes.storageFailed()
	if at := s.LastStorageFailure(); !at.After(security) {
		t.Errorf("last failure = %v, want the later one of the task store", at)
	}
}

func TestOtherFailedWritesAreNoStorageFailure(t *testing.T) {
	s := openTest(t, t.TempDir(), Options{})
	ctx := context.Background()
	insert := func(q *Queries) error { return insertVersion(ctx, q, 100) }
	if err := s.WriteTx(ctx, insert); err != nil {
		t.Fatal(err)
	}
	if code := sqliteCode(s.WriteTx(ctx, insert)); code != sqlite3.SQLITE_CONSTRAINT {
		t.Fatalf("second insert: code %d, want a constraint error", code)
	}
	refused := errors.New("refused")
	if err := s.WriteTx(ctx, func(*Queries) error { return refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	lockWriter(t, s.Task, 50)
	if code := sqliteCode(s.WriteTx(ctx, insert)); code != sqlite3.SQLITE_BUSY {
		t.Fatalf("locked out: code %d, want busy", code)
	}
	if at := s.LastStorageFailure(); !at.IsZero() {
		t.Errorf("last storage failure = %v, want none", at)
	}
}

func lockWriter(t *testing.T, d *Database, busyTimeoutMS int) (release func()) {
	t.Helper()
	ctx := context.Background()
	if _, err := d.Writer.Exec(fmt.Sprintf("PRAGMA busy_timeout = %d", busyTimeoutMS)); err != nil {
		t.Fatal(err)
	}
	outside := sql.OpenDB(connector{dsn: filepath.ToSlash(d.Path), driver: &sqlite.Driver{}})
	t.Cleanup(func() { _ = outside.Close() })
	conn, err := outside.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
			t.Error(err)
		}
	}
}

func (p *writeProgress) state() (blocked, rechecking bool, inFlight int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.blockedSince.IsZero(), p.rechecking, len(p.started)
}

func (p *writeProgress) begun() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.next
}

func waitUntil(t *testing.T, what string, within time.Duration, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %v", what, within)
		}
	}
}

func blockUntilPaused(t *testing.T, s *Store) {
	t.Helper()
	p := &s.Security.writes
	blockedWrite := p.begun() + 1
	if err := s.SecurityWriteTx(context.Background(), nothing); err == nil {
		t.Fatal("wrote through the lock")
	}
	waitUntil(t, "the loop pauses after its first recheck", 10*time.Second, func() bool {
		rechecked := p.begun() > blockedWrite
		blocked, rechecking, inFlight := p.state()
		return rechecked && blocked && rechecking && inFlight == 0
	})
}

func TestACommitEndsTheRecheckLoopAndTheNextBlockStartsAtOnce(t *testing.T) {
	t.Parallel()
	s := openTest(t, t.TempDir(), Options{})
	release := lockWriter(t, s.Security, 50)
	blockUntilPaused(t, s)
	release()
	if err := s.SecurityWriteTx(context.Background(), nothing); err != nil {
		t.Fatal(err)
	}
	stopped := func() bool {
		blocked, rechecking, _ := s.Security.writes.state()
		return !blocked && !rechecking
	}
	waitUntil(t, "the loop ends after a commit", RecheckPause/2, stopped)
	release = lockWriter(t, s.Security, 1000)
	if err := s.SecurityWriteTx(context.Background(), nothing); err == nil {
		t.Fatal("wrote through the lock")
	}
	release()
	waitUntil(t, "the first recheck runs at once", RecheckPause/2, stopped)
}

func TestCloseEndsTheRecheckPauseAtOnce(t *testing.T) {
	t.Parallel()
	s := openTest(t, t.TempDir(), Options{})
	lockWriter(t, s.Security, 50)
	blockUntilPaused(t, s)
	closePromptly(t, s)
}

func TestCloseEndsARunningRecheckAtOnce(t *testing.T) {
	t.Parallel()
	s := openTest(t, t.TempDir(), Options{})
	lockWriter(t, s.Security, BusyTimeoutMS)
	if err := s.SecurityWriteTx(context.Background(), nothing); err == nil {
		t.Fatal("wrote through the lock")
	}
	waitUntil(t, "the first recheck starts", time.Second, func() bool {
		_, _, inFlight := s.Security.writes.state()
		return inFlight == 1
	})
	closePromptly(t, s)
}

func closePromptly(t *testing.T, s *Store) {
	t.Helper()
	started := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("Close took %v", took)
	}
	if _, rechecking, _ := s.Security.writes.state(); rechecking {
		t.Error("the recheck loop outlived the store")
	}
}
