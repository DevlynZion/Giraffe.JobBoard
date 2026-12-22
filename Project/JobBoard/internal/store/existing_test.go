package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestExistingOnlyNeverCreatesOrMigrates(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "inst")
	if _, err := Open(ctx, dir, Options{ExistingOnly: true}); !errors.Is(err, ErrNoStores) {
		t.Fatalf("missing folder: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder was created: %v", err)
	}

	st, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(ctx, dir, Options{ExistingOnly: true}); err != nil {
		t.Fatalf("current schema: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	newer := fstest.MapFS{"9999_later.sql": {Data: []byte(`CREATE TABLE later (id INTEGER) STRICT;`)}}
	if _, err := Open(ctx, dir, Options{ExistingOnly: true, TaskMigrations: newer}); !errors.Is(err, ErrSchemaTooOld) {
		t.Fatalf("older schema: %v", err)
	}
}
