package store

import (
	"slices"
	"strings"
	"testing"
)

const subtaskTextLimitVersion = 9

func TestSubtaskTextLimitMigrationKeepsEveryRow(t *testing.T) {
	dir := t.TempDir()
	old := openEmbedded(t, dir, taskMigrationsBefore(t, subtaskTextLimitVersion))
	seedItems(t, old.Task.Writer)
	mustExec(t, old.Task.Writer, `UPDATE subtask SET text = ? WHERE id = 3`, strings.Repeat("é", 200))
	const query = `SELECT * FROM subtask ORDER BY id`
	before := rowsAsText(t, old.Task.Writer, query)
	if len(before) != 3 {
		t.Fatalf("seeded %d subtasks, want 3", len(before))
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	pool := openEmbedded(t, dir, nil).Task.Writer
	if after := rowsAsText(t, pool, query); !slices.Equal(after, before) {
		t.Errorf("subtasks after the migration = %q, want %q", after, before)
	}
	if broken := rowsAsText(t, pool, `PRAGMA foreign_key_check`); len(broken) != 0 {
		t.Errorf("foreign_key_check = %q", broken)
	}
	mustExec(t, pool, `UPDATE subtask SET text = ? WHERE id = 3`, strings.Repeat("é", 500))
	mustExec(t, pool, `DELETE FROM ticket WHERE id = 1`)
	if left := rowsAsText(t, pool, `SELECT id FROM subtask`); len(left) != 1 {
		t.Errorf("subtasks after deleting their ticket = %q, want the other ticket's row", left)
	}
}

func TestSubtaskTextLimitMigrationKeepsRemovedIDsUsed(t *testing.T) {
	for name, remove := range map[string]string{
		"newest removed": `DELETE FROM subtask WHERE id = 20`,
		"all removed":    `DELETE FROM subtask`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			old := openEmbedded(t, dir, taskMigrationsBefore(t, subtaskTextLimitVersion))
			seedItems(t, old.Task.Writer)
			mustExec(t, old.Task.Writer, remove)
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}
			pool := openEmbedded(t, dir, nil).Task.Writer
			if id, _ := addItems(t, pool, 1); id != 21 {
				t.Errorf("next subtask ID = %d, want 21", id)
			}
			if counters := rowsAsText(t, pool, `SELECT seq FROM sqlite_sequence WHERE name LIKE 'subtask%'`); len(counters) != 1 {
				t.Errorf("subtask counters = %q, want one", counters)
			}
		})
	}
}
