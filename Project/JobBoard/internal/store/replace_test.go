package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func thingStore(t *testing.T, dir string, ids ...int) *Store {
	t.Helper()
	thing := migrationFS(map[string]string{"0001_thing.sql": "CREATE TABLE thing (id INTEGER PRIMARY KEY) STRICT;"})
	s := openTest(t, dir, Options{TaskMigrations: thing, SecurityMigrations: thing})
	for _, id := range ids {
		if _, err := s.Task.Writer.Exec("INSERT INTO thing (id) VALUES (?)", id); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestFoldDatabaseRefusesOneInUse(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := thingStore(t, dir, 1)
	if err := FoldDatabase(ctx, s.Task.Path); !errors.Is(err, ErrInUse) {
		t.Fatalf("FoldDatabase of an open store = %v, want ErrInUse", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := FoldDatabase(ctx, s.Task.Path); err != nil {
		t.Fatal(err)
	}
	if err := FoldDatabase(ctx, filepath.Join(dir, "missing.db")); err != nil {
		t.Errorf("FoldDatabase of a missing file = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); err == nil {
		t.Error("FoldDatabase created the missing file")
	}
}

func TestFoldDatabaseTellsADamagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), TaskFileName)
	if err := os.WriteFile(path, make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := FoldDatabase(context.Background(), path); !errors.Is(err, ErrDamaged) {
		t.Errorf("FoldDatabase of a damaged file = %v, want ErrDamaged", err)
	}
}

func TestReplaceDatabaseLeavesNoOldLog(t *testing.T) {
	ctx := context.Background()
	dir, other := t.TempDir(), t.TempDir()
	if err := thingStore(t, dir, 1).Close(); err != nil {
		t.Fatal(err)
	}
	if err := thingStore(t, other, 2, 3).Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, TaskFileName)
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(target+suffix, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(other, TaskFileName)
	if err := FoldDatabase(ctx, source); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceDatabase(source, target); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(target + suffix); err == nil {
			t.Errorf("the old %s file is still there", suffix)
		}
	}
	s := thingStore(t, dir)
	var n int
	if err := s.Task.Reader.QueryRow("SELECT SUM(id) FROM thing").Scan(&n); err != nil || n != 5 {
		t.Errorf("sum of the IDs = %d (%v), want 5 from the new file", n, err)
	}
}
