package storetest

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func open(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func column(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestCopyMatchesAPlainStore(t *testing.T) {
	plain, copied := open(t, t.TempDir()), open(t, DataDir(t))
	for _, query := range []string{
		`SELECT type || ' ' || name || ' ' || tbl_name || ' ' || COALESCE(sql, '') FROM sqlite_schema ORDER BY type, name`,
		`SELECT version || ' ' || app_version FROM schema_migration ORDER BY version`,
		`PRAGMA journal_mode`,
	} {
		for _, pair := range [][2]*store.Database{{plain.Task, copied.Task}, {plain.Security, copied.Security}} {
			want, got := column(t, pair[0].Reader, query), column(t, pair[1].Reader, query)
			if len(want) == 0 || !slices.Equal(got, want) {
				t.Errorf("%s database, %s:\ncopy  %q\nplain %q", pair[0].Name, query, got, want)
			}
		}
	}
}

func TestCopyHasNoPendingMigrations(t *testing.T) {
	st, err := store.Open(context.Background(), DataDir(t), store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatalf("open the copy without migrating it: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCopiesAreIndependent(t *testing.T) {
	first, second := open(t, DataDir(t)), open(t, DataDir(t))
	if _, err := first.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('alice', 'alice', 'human', 1)`); err != nil {
		t.Fatal(err)
	}
	third := open(t, DataDir(t))
	const names = `SELECT name FROM account`
	if got := column(t, first.Task.Reader, names); !slices.Equal(got, []string{"alice"}) {
		t.Errorf("accounts in the written copy = %q, want alice", got)
	}
	for _, other := range []*store.Store{second, third} {
		if got := column(t, other.Task.Reader, names); len(got) != 0 {
			t.Errorf("accounts in another copy = %q, want none", got)
		}
	}
}

func TestALeftOverLogIsRefused(t *testing.T) {
	_, err := readClosedStore(fstest.MapFS{store.TaskFileName: {}, store.SecurityFileName: {}, store.TaskFileName + "-wal": {}})
	if err == nil {
		t.Error("a store with a write-ahead log left behind was accepted as a template")
	}
}
