package store

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
)

const itemIDsVersion = 7

func taskMigrationsBefore(t *testing.T, version int64) fs.FS {
	t.Helper()
	migrations, err := loadMigrations(embeddedTaskMigrations())
	if err != nil {
		t.Fatal(err)
	}
	older := fstest.MapFS{}
	for _, m := range migrations {
		if m.Version < version {
			older[fmt.Sprintf("%04d_%s.sql", m.Version, m.Name)] = &fstest.MapFile{Data: []byte(m.SQL)}
		}
	}
	return older
}

func openEmbedded(t *testing.T, dir string, task fs.FS) *Store {
	t.Helper()
	s, err := Open(context.Background(), dir, Options{TaskMigrations: task})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func rowsAsText(t *testing.T, pool *sql.DB, query string) []string {
	t.Helper()
	rows, err := pool.QueryContext(context.Background(), query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%v %v", columns, values))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func insertedID(t *testing.T, pool *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRowContext(context.Background(), query+" RETURNING id", args...).Scan(&id); err != nil {
		t.Fatalf("insert %q: %v", query, err)
	}
	return id
}

func addItems(t *testing.T, pool *sql.DB, ticketID int64) (subtaskID, linkID int64) {
	t.Helper()
	return insertedID(t, pool, `INSERT INTO subtask (ticket_id, text, position, created_at, updated_at) VALUES (?, 'x', 'z', 1, 1)`, ticketID),
		insertedID(t, pool, `INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (?, 'branch', 'new', 1)`, ticketID)
}

func seedItems(t *testing.T, pool *sql.DB) {
	t.Helper()
	seedSchemaFixture(t, pool)
	mustExec(t, pool, `INSERT INTO pull_request (id, repo_github_id, number, url, state) VALUES (4, 1, 37, 'https://github.com/o/r/pull/37', 'open')`)
	mustExec(t, pool, `INSERT INTO subtask (id, ticket_id, text, done, position, created_at, created_by, updated_at, updated_by) VALUES
		(3, 1, 'first', 1, 'a1', 10, 1, 11, 2),
		(8, 1, 'second', 0, 'a0', 12, NULL, 13, NULL),
		(20, 2, 'other ticket', 0, 'a0', 14, 2, 15, 1)`)
	mustExec(t, pool, `INSERT INTO ticket_link (id, ticket_id, kind, value, pull_request_id, created_at, created_by) VALUES
		(2, 1, 'pr', 'https://github.com/o/r/pull/37', 4, 10, 1),
		(5, 1, 'branch', 'spike', NULL, 11, NULL),
		(6, 1, 'issue', 'https://github.com/o/r/issues/1', NULL, 12, 2),
		(30, 2, 'url', 'http://example.com', NULL, 13, 1)`)
}

func TestItemIDMigrationKeepsEveryRow(t *testing.T) {
	dir := t.TempDir()
	old := openEmbedded(t, dir, taskMigrationsBefore(t, itemIDsVersion))
	seedItems(t, old.Task.Writer)
	queries := []string{`SELECT * FROM subtask ORDER BY id`, `SELECT * FROM ticket_link ORDER BY id`}
	var before [][]string
	for _, query := range queries {
		before = append(before, rowsAsText(t, old.Task.Writer, query))
	}
	if len(before[0]) != 3 || len(before[1]) != 4 {
		t.Fatalf("seeded %d subtasks and %d links, want 3 and 4", len(before[0]), len(before[1]))
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	pool := openEmbedded(t, dir, nil).Task.Writer
	for i, query := range queries {
		if after := rowsAsText(t, pool, query); !slices.Equal(after, before[i]) {
			t.Errorf("%s after the migration = %q, want %q", query, after, before[i])
		}
	}
	if broken := rowsAsText(t, pool, `PRAGMA foreign_key_check`); len(broken) != 0 {
		t.Errorf("foreign_key_check = %q", broken)
	}
	if subtaskID, linkID := addItems(t, pool, 1); subtaskID != 21 || linkID != 31 {
		t.Errorf("next IDs = %d and %d, want 21 and 31", subtaskID, linkID)
	}
	mustExec(t, pool, `DELETE FROM ticket WHERE id = 1`)
	for _, query := range []string{`SELECT id FROM subtask WHERE ticket_id = 1`, `SELECT id FROM ticket_link WHERE ticket_id = 1`} {
		if left := rowsAsText(t, pool, query); len(left) != 0 {
			t.Errorf("%s after deleting the ticket = %q", query, left)
		}
	}
	for _, query := range []string{`SELECT id FROM subtask`, `SELECT id FROM ticket_link`} {
		if left := rowsAsText(t, pool, query); len(left) != 1 {
			t.Errorf("%s = %q, want the other ticket's row", query, left)
		}
	}
}

func TestItemIDsAreNotReusedAfterACascadeOrARestart(t *testing.T) {
	dir := t.TempDir()
	s := openEmbedded(t, dir, nil)
	seedSchemaFixture(t, s.Task.Writer)
	subtaskID, linkID := addItems(t, s.Task.Writer, 1)
	mustExec(t, s.Task.Writer, `DELETE FROM ticket WHERE id = 1`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	nextSubtask, nextLink := addItems(t, openEmbedded(t, dir, nil).Task.Writer, 2)
	if nextSubtask <= subtaskID || nextLink <= linkID {
		t.Errorf("new IDs %d and %d, want above the removed %d and %d", nextSubtask, nextLink, subtaskID, linkID)
	}
}

func TestSubtaskAndLinkRules(t *testing.T) {
	pool := openTaskSchema(t)
	seedItems(t, pool)
	for _, values := range []string{
		`(1, '', 0, 'a', 1, NULL, 1, NULL)`,
		`(1, 'x', 2, 'a', 1, NULL, 1, NULL)`,
	} {
		mustFail(t, pool, "CHECK constraint failed", `INSERT INTO subtask (ticket_id, text, done, position, created_at, created_by, updated_at, updated_by) VALUES `+values)
	}
	for _, values := range []string{
		`(1, 'commit', 'https://example.com', NULL)`,
		`(1, 'branch', 'other', 4)`,
		`(1, 'url', 'ftp://example.com', NULL)`,
	} {
		mustFail(t, pool, "CHECK constraint failed", `INSERT INTO ticket_link (ticket_id, kind, value, pull_request_id, created_at) SELECT v.*, 1 FROM (VALUES `+values+`) v`)
	}
	mustFail(t, pool, "UNIQUE constraint failed", `INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (1, 'branch', 'spike', 1)`)
	for _, query := range []string{
		`INSERT INTO subtask (ticket_id, text, position, created_at, updated_at) VALUES (99, 'x', 'a', 1, 1)`,
		`INSERT INTO subtask (ticket_id, text, position, created_at, created_by, updated_at) VALUES (1, 'x', 'a', 1, 99, 1)`,
		`INSERT INTO subtask (ticket_id, text, position, created_at, updated_at, updated_by) VALUES (1, 'x', 'a', 1, 1, 99)`,
		`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (99, 'branch', 'x', 1)`,
		`INSERT INTO ticket_link (ticket_id, kind, value, created_at, created_by) VALUES (1, 'branch', 'x', 1, 99)`,
		`INSERT INTO ticket_link (ticket_id, kind, value, created_at, pull_request_id) VALUES (1, 'pr', 'https://github.com/o/r/pull/1', 1, 99)`,
	} {
		mustFail(t, pool, "FOREIGN KEY constraint failed", query)
	}
}
