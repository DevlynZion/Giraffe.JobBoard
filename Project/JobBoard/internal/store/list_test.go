package store

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

func queryPlan(t *testing.T, pool *sql.DB, file, name string) string {
	t.Helper()
	source, err := fs.ReadFile(os.DirFS("queries"), file)
	if err != nil {
		t.Fatal(err)
	}
	_, query, found := strings.Cut(string(source), "-- name: "+name+" :many\n")
	if !found {
		t.Fatalf("no query named %s", name)
	}
	query, _, _ = strings.Cut(query, ";")
	argument := regexp.MustCompile(`sqlc\.n?arg\((\w+)\)`)
	var args []any
	seen := map[string]bool{}
	for _, match := range argument.FindAllStringSubmatch(query, -1) {
		if !seen[match[1]] {
			seen[match[1]] = true
			args = append(args, sql.Named(match[1], 1))
		}
	}
	rows, err := pool.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+argument.ReplaceAllString(query, ":$1"), args...)
	if err != nil {
		t.Fatalf("explain %s: %v", name, err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}

func TestListQueriesReadTheirIndexInOrder(t *testing.T) {
	pool := openTaskSchema(t)
	for name, index := range map[string]string{
		"ListColumnTickets":   "SEARCH t USING INDEX ticket_board (board_id=? AND stage=? AND priority>?)",
		"ListArchivedTickets": "SEARCH t USING INDEX ticket_closed (board_id=? AND closed_at<?)",
	} {
		plan := queryPlan(t, pool, "list.sql", name)
		if !strings.Contains(plan, index) || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("%s does not read %q in order:\n%s", name, index, plan)
		}
	}
	if plan := queryPlan(t, pool, "list.sql", "ListClosedTickets"); !strings.Contains(plan, "SEARCH t USING INDEX ticket_closed (board_id=?)") {
		t.Errorf("ListClosedTickets does not use ticket_closed:\n%s", plan)
	}
}
