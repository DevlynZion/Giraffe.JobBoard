package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"slices"
	"strings"
	"testing"
)

func openTaskSchema(t *testing.T) *sql.DB {
	t.Helper()
	s, err := Open(context.Background(), t.TempDir(), Options{AppVersion: "schema-test"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.Task.Writer
}

func mustExec(t *testing.T, pool *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := pool.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func mustFail(t *testing.T, pool *sql.DB, want, query string, args ...any) {
	t.Helper()
	_, err := pool.ExecContext(context.Background(), query, args...)
	if err == nil {
		t.Fatalf("exec %q succeeded, want error containing %q", query, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("exec %q error = %v, want it to contain %q", query, err, want)
	}
}

func blobHash(content string) []byte {
	sum := sha256.Sum256([]byte(content))
	return sum[:]
}

func seedSchemaFixture(t *testing.T, pool *sql.DB) {
	t.Helper()
	mustExec(t, pool, `INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES
		(1, 'claude', 'Claude', 'builtin', 1),
		(2, 'codex', 'Codex', 'builtin', 1)`)
	mustExec(t, pool, `INSERT INTO ai_model (id, product_id, model_key, display_name, source, updated_at) VALUES
		(1, 1, 'claude-opus-5-5', 'Claude Opus 5.5', 'builtin', 1),
		(2, 2, 'codex-1', 'Codex 1', 'builtin', 1)`)
	mustExec(t, pool, `INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1)`)
	mustExec(t, pool, `INSERT INTO board (id, key, name, created_at, updated_at) VALUES
		(1, 'GJ', 'Giraffe', 1, 1),
		(2, 'OT', 'Other', 1, 1)`)
	mustExec(t, pool, `INSERT INTO enrollment_credential (id, board_id, secret_hash, created_at, created_by, expires_at) VALUES (1, 1, x'01', 1, 1, 2)`)
	mustExec(t, pool, `INSERT INTO account (id, name, name_skeleton, kind, agent_product_id, enrolled_via, created_at) VALUES (2, 'claude@feat', 'claude@feat', 'agent', 1, 1, 1)`)
	mustExec(t, pool, `INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES
		(1, 1, 1, 'Epic on GJ', 1, 1),
		(2, 2, 1, 'Epic on OT', 1, 1)`)
	mustExec(t, pool, `INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES
		(1, 1, 1, 'First', 'a', 1, 1),
		(2, 1, 2, 'Second', 'b', 1, 1),
		(3, 2, 1, 'Other board', 'a', 1, 1)`)
}

func TestTaskSchemaHasEveryTableAndIndex(t *testing.T) {
	pool := openTaskSchema(t)
	ctx := context.Background()
	rows, err := pool.QueryContext(ctx, `SELECT type, name FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatalf("query sqlite_schema: %v", err)
	}
	defer func() { _ = rows.Close() }()
	found := map[string][]string{}
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			t.Fatalf("scan: %v", err)
		}
		found[kind] = append(found[kind], name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	tables := []string{
		"schema_migration", "instance", "instance_setting", "board_setting", "ai_product", "ai_model",
		"account", "passkey", "api_token", "web_session", "invitation", "cli_signin", "enrollment_credential",
		"worktree", "step_up", "board", "board_member", "epic", "ticket", "label", "ticket_label", "subtask",
		"ticket_link", "comment", "dependency", "claim", "review_claim", "agent_session", "text_blob",
		"activity", "board_event", "idempotency_key", "clearout", "pull_request", "github_state", "backup",
		"ticket_fts",
	}
	indexes := []string{
		"account_idle", "ticket_next", "ticket_board", "ticket_done", "ticket_closed", "ticket_epic",
		"ticket_review", "comment_ticket", "dependency_blocker", "claim_holder", "claim_stale",
		"review_claim_stale", "review_claim_holder", "activity_ticket", "activity_board",
		"ticket_clearout", "epic_clearout", "subtask_ticket", "agent_session_ticket", "activity_epic",
		"ticket_description", "comment_body",
	}
	triggers := []string{
		"board_key_immutable", "account_kind_immutable", "passkey_human_insert", "passkey_human_update",
		"web_session_human_insert", "web_session_human_update", "ticket_epic_same_board_insert",
		"ticket_epic_same_board_update", "ticket_model_of_product_insert", "ticket_model_of_product_update",
		"dependency_same_board_insert", "dependency_same_board_update", "activity_append_only",
		"ticket_fts_ticket_insert", "ticket_fts_ticket_update", "ticket_fts_ticket_delete",
		"ticket_fts_comment_insert", "ticket_fts_comment_update", "ticket_fts_comment_delete",
	}
	for kind, want := range map[string][]string{"table": tables, "index": indexes, "trigger": triggers} {
		for _, name := range want {
			if !slices.Contains(found[kind], name) {
				t.Errorf("%s %q missing", kind, name)
			}
		}
	}
	for _, table := range tables {
		if table == "ticket_fts" {
			continue
		}
		var strict int
		if err := pool.QueryRowContext(ctx, `SELECT strict FROM pragma_table_list WHERE name = ?`, table).Scan(&strict); err != nil {
			t.Fatalf("table_list %s: %v", table, err)
		}
		if strict != 1 {
			t.Errorf("table %q is not STRICT", table)
		}
	}
}

func TestTaskSchemaSmokeQuery(t *testing.T) {
	s, err := Open(context.Background(), t.TempDir(), Options{AppVersion: "schema-test"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	seedSchemaFixture(t, s.Task.Writer)
	err = s.ReadTx(context.Background(), func(q *Queries) error {
		counts, err := q.SchemaSmokeCounts(context.Background())
		if err != nil {
			return err
		}
		if counts.Boards != 2 || counts.Tickets != 3 || counts.Accounts != 2 {
			t.Errorf("counts = %+v, want 2 boards, 3 tickets, 2 accounts", counts)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("SchemaSmokeCounts: %v", err)
	}
}

func TestTaskSchemaForeignKeysAreConsistent(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	rows, err := pool.QueryContext(context.Background(), `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		t.Fatal("foreign_key_check reported a violation")
	}
}

func TestBoardKeyFormatCheck(t *testing.T) {
	pool := openTaskSchema(t)
	for _, key := range []string{"A", "ABCDEFG", "gj", "G1", "G-J", ""} {
		mustFail(t, pool, "CHECK constraint failed", `INSERT INTO board (key, name, created_at, updated_at) VALUES (?, 'x', 1, 1)`, key)
	}
	for _, key := range []string{"GJ", "ABCDEF"} {
		mustExec(t, pool, `INSERT INTO board (key, name, created_at, updated_at) VALUES (?, 'x', 1, 1)`, key)
	}
}

func TestBoardKeyImmutableOnceTicketed(t *testing.T) {
	pool := openTaskSchema(t)
	mustExec(t, pool, `INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'x', 1, 1)`)
	mustExec(t, pool, `UPDATE board SET key = 'GX' WHERE id = 1`)
	mustExec(t, pool, `UPDATE board SET next_ticket_number = 2 WHERE id = 1`)
	mustFail(t, pool, "board key cannot change", `UPDATE board SET key = 'GY' WHERE id = 1`)
	mustExec(t, pool, `UPDATE board SET name = 'renamed', key = 'GX' WHERE id = 1`)
}

func TestPasskeyAndWebSessionOnlyForHumans(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	mustFail(t, pool, "passkeys belong to human accounts only",
		`INSERT INTO passkey (account_id, credential_id, public_key, name, created_at) VALUES (2, x'02', x'03', 'k', 1)`)
	mustExec(t, pool, `INSERT INTO passkey (id, account_id, credential_id, public_key, name, created_at) VALUES (1, 1, x'01', x'03', 'k', 1)`)
	mustFail(t, pool, "passkeys belong to human accounts only", `UPDATE passkey SET account_id = 2 WHERE id = 1`)
	mustFail(t, pool, "web sessions belong to human accounts only",
		`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at) VALUES (2, x'02', 1, 1, 2)`)
	mustExec(t, pool, `INSERT INTO web_session (id, account_id, session_hash, epoch, created_at, expires_at) VALUES (1, 1, x'01', 1, 1, 2)`)
	mustFail(t, pool, "web sessions belong to human accounts only", `UPDATE web_session SET account_id = 2 WHERE id = 1`)
	mustFail(t, pool, "account kind cannot change", `UPDATE account SET kind = 'agent', invited_via = NULL WHERE id = 1`)
}

func TestTicketEpicMustBeOnSameBoard(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	mustFail(t, pool, "ticket epic must be on the same board",
		`INSERT INTO ticket (board_id, number, title, rank, epic_id, created_at, updated_at) VALUES (1, 3, 't', 'c', 2, 1, 1)`)
	mustFail(t, pool, "ticket epic must be on the same board", `UPDATE ticket SET epic_id = 2 WHERE id = 1`)
	mustExec(t, pool, `UPDATE ticket SET epic_id = 1 WHERE id = 1`)
	mustFail(t, pool, "ticket epic must be on the same board", `UPDATE ticket SET board_id = 2, number = 9 WHERE id = 1`)
}

func TestTicketModelMustBelongToProduct(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	mustFail(t, pool, "ticket AI model must belong to its AI product",
		`INSERT INTO ticket (board_id, number, title, rank, ai_product_id, ai_model_id, created_at, updated_at) VALUES (1, 3, 't', 'c', 1, 2, 1, 1)`)
	mustFail(t, pool, "ticket AI model must belong to its AI product", `UPDATE ticket SET ai_model_id = 1 WHERE id = 1`)
	mustExec(t, pool, `UPDATE ticket SET ai_product_id = 1, ai_model_id = 1 WHERE id = 1`)
	mustFail(t, pool, "ticket AI model must belong to its AI product", `UPDATE ticket SET ai_product_id = 2 WHERE id = 1`)
	mustExec(t, pool, `UPDATE ticket SET ai_product_id = 2, ai_model_id = NULL WHERE id = 1`)
}

func TestDependencyRules(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	mustFail(t, pool, "CHECK constraint failed",
		`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (1, 1, 1, 1)`)
	mustFail(t, pool, "dependency tickets must be on the dependency board",
		`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (1, 3, 1, 1)`)
	mustFail(t, pool, "dependency tickets must be on the dependency board",
		`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (1, 2, 2, 1)`)
	mustExec(t, pool, `INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (1, 2, 1, 1)`)
	mustFail(t, pool, "dependency tickets must be on the dependency board", `UPDATE dependency SET blocker_id = 3 WHERE ticket_id = 1`)
}

func TestTextSizeChecks(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	long := strings.Repeat("é", 201)
	mustFail(t, pool, "CHECK constraint failed", `UPDATE ticket SET title = ? WHERE id = 1`, long)
	mustFail(t, pool, "CHECK constraint failed", `UPDATE ticket SET title = '' WHERE id = 1`)
	mustFail(t, pool, "CHECK constraint failed", `UPDATE epic SET title = ? WHERE id = 1`, long)
	mustExec(t, pool, `UPDATE ticket SET title = ? WHERE id = 1`, long[:400])
	addSubtask := `INSERT INTO subtask (ticket_id, text, position, created_at, updated_at) VALUES (1, ?, 'a', 1, 1)`
	mustFail(t, pool, "CHECK constraint failed", addSubtask, "")
	mustFail(t, pool, "CHECK constraint failed", addSubtask, strings.Repeat("é", 501))
	mustExec(t, pool, addSubtask, strings.Repeat("é", 500))
	big := strings.Repeat("x", 65537)
	mustFail(t, pool, "CHECK constraint failed", `INSERT INTO text_blob (hash, content, created_at) VALUES (?, ?, 1)`, blobHash(big), big)
	mustExec(t, pool, `INSERT INTO text_blob (hash, content, created_at) VALUES (?, ?, 1)`, blobHash(big[1:]), big[1:])
}

func TestActivityRejectsPlainUpdate(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	mustExec(t, pool, `INSERT INTO web_session (id, account_id, session_hash, epoch, created_at, expires_at) VALUES (1, 1, x'01', 1, 1, 2)`)
	mustExec(t, pool, `INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (3, 1, 2, 'Empty epic', 1, 1)`)
	mustExec(t, pool, `INSERT INTO activity (id, board_id, ticket_id, epic_id, at, actor_id, interface, session_id, action, field, old_value, new_value, message)
		VALUES (1, 1, 1, 3, 1, 1, 'web', 1, 'ticket.edit', 'title', '"a"', '"secret"', 'changed title')`)
	mustFail(t, pool, "activity is append-only", `UPDATE activity SET message = 'rewritten' WHERE id = 1`)
	mustFail(t, pool, "activity is append-only", `UPDATE activity SET action = 'ticket.move' WHERE id = 1`)
	mustFail(t, pool, "activity is append-only", `UPDATE activity SET new_value = '"x"' WHERE id = 1`)
	mustExec(t, pool, `UPDATE activity SET new_value = '{"redacted":true}', redacted_at = 5, redacted_by = 1 WHERE id = 1`)
	mustFail(t, pool, "activity is append-only", `UPDATE activity SET redacted_at = NULL WHERE id = 1`)
	mustFail(t, pool, "activity is append-only", `UPDATE activity SET old_value = NULL, redacted_at = 6 WHERE id = 1`)
	mustExec(t, pool, `DELETE FROM epic WHERE id = 3`)
	mustExec(t, pool, `DELETE FROM web_session WHERE id = 1`)
	var epicID, sessionID sql.NullInt64
	if err := pool.QueryRowContext(context.Background(), `SELECT epic_id, session_id FROM activity WHERE id = 1`).Scan(&epicID, &sessionID); err != nil {
		t.Fatalf("select activity: %v", err)
	}
	if epicID.Valid || sessionID.Valid {
		t.Fatalf("epic_id = %v, session_id = %v, want both NULL after their rows were deleted", epicID, sessionID)
	}
}

func TestClaimNextUsesTicketNextIndex(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	rows, err := pool.QueryContext(context.Background(), `EXPLAIN QUERY PLAN
SELECT t.id
FROM ticket AS t INDEXED BY ticket_next
WHERE t.board_id = :board_id
  AND t.stage = 'ready' AND t.closed = 0
  AND t.unfinished_blockers = 0 AND t.clearout_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM claim c WHERE c.ticket_id = t.id)
  AND (:epic_id IS NULL OR t.epic_id = :epic_id)
  AND (:only_mine = 0 OR t.ai_product_id IS NULL OR t.ai_product_id = :agent_product_id)
  AND (t.attention = 0 OR :may_take_over_stale = 1)
ORDER BY (t.ai_product_id IS NOT NULL AND t.ai_product_id <> :agent_product_id),
         t.priority, t.rank, t.created_at
LIMIT 1`,
		sql.Named("board_id", 1), sql.Named("epic_id", nil), sql.Named("only_mine", 0),
		sql.Named("agent_product_id", 1), sql.Named("may_take_over_stale", 0))
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "SEARCH t USING INDEX ticket_next") {
		t.Fatalf("claim-next plan does not use ticket_next:\n%s", joined)
	}
}

func ftsMatches(t *testing.T, pool *sql.DB, query string) []int64 {
	t.Helper()
	rows, err := pool.QueryContext(context.Background(), `SELECT rowid FROM ticket_fts WHERE ticket_fts MATCH ? ORDER BY rowid`, query)
	if err != nil {
		t.Fatalf("match %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return ids
}

func expectMatches(t *testing.T, pool *sql.DB, query string, want ...int64) {
	t.Helper()
	if got := ftsMatches(t, pool, query); !slices.Equal(got, want) {
		t.Fatalf("match %q = %v, want %v", query, got, want)
	}
}

func TestTicketFullTextIndexFollowsTicketsAndComments(t *testing.T) {
	pool := openTaskSchema(t)
	seedSchemaFixture(t, pool)
	expectMatches(t, pool, "first", 1)

	mustExec(t, pool, `UPDATE ticket SET title = 'Giraffe login' WHERE id = 1`)
	expectMatches(t, pool, "first")
	expectMatches(t, pool, "giraffe", 1)

	mustExec(t, pool, `INSERT INTO text_blob (hash, content, created_at) VALUES (?, 'Passkey ceremony détails', 1)`, blobHash("d"))
	mustExec(t, pool, `UPDATE ticket SET description_blob = ? WHERE id = 1`, blobHash("d"))
	expectMatches(t, pool, "description:ceremony", 1)
	expectMatches(t, pool, "details", 1)

	mustExec(t, pool, `INSERT INTO text_blob (hash, content, created_at) VALUES (?, 'Seen a zebra here', 1)`, blobHash("c1"))
	mustExec(t, pool, `INSERT INTO text_blob (hash, content, created_at) VALUES (?, 'And an okapi', 1)`, blobHash("c2"))
	mustExec(t, pool, `INSERT INTO comment (id, ticket_id, account_id, body_blob, created_at) VALUES (1, 2, 1, ?, 1)`, blobHash("c1"))
	mustExec(t, pool, `INSERT INTO comment (id, ticket_id, account_id, body_blob, created_at) VALUES (2, 2, 1, ?, 1)`, blobHash("c2"))
	expectMatches(t, pool, "comments:zebra", 2)
	expectMatches(t, pool, "okapi", 2)

	mustExec(t, pool, `UPDATE comment SET removed_at = 2, removed_by = 1 WHERE id = 1`)
	expectMatches(t, pool, "zebra")
	expectMatches(t, pool, "okapi", 2)

	mustExec(t, pool, `UPDATE comment SET redacted_at = 3, redacted_by = 1 WHERE id = 2`)
	expectMatches(t, pool, "okapi")
	expectMatches(t, pool, "second", 2)

	mustExec(t, pool, `INSERT INTO comment (id, ticket_id, account_id, body_blob, created_at) VALUES (3, 2, 1, ?, 1)`, blobHash("c1"))
	expectMatches(t, pool, "zebra", 2)
	mustExec(t, pool, `DELETE FROM comment WHERE id = 3`)
	expectMatches(t, pool, "zebra")

	mustExec(t, pool, `INSERT INTO comment (id, ticket_id, account_id, body_blob, created_at) VALUES (4, 2, 1, ?, 1)`, blobHash("c1"))
	mustExec(t, pool, `DELETE FROM ticket WHERE id = 2`)
	expectMatches(t, pool, "zebra")
	expectMatches(t, pool, "second")
	expectMatches(t, pool, "giraffe", 1)
}

func TestDeletingAWebSessionFindsItsActivityByIndex(t *testing.T) {
	pool := openTaskSchema(t)
	var id, parent, unused int
	var plan string
	err := pool.QueryRowContext(context.Background(), `EXPLAIN QUERY PLAN UPDATE activity SET session_id = NULL WHERE session_id = ?`, 1).Scan(&id, &parent, &unused, &plan)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	if !strings.Contains(plan, "INDEX activity_session") {
		t.Errorf("plan = %q, want the activity_session index", plan)
	}
}

func TestTheClearoutPurgeFindsReferencesByIndex(t *testing.T) {
	pool := openTaskSchema(t)
	for index, query := range map[string]string{
		"ticket_clearout":      `SELECT id FROM ticket WHERE clearout_id = ?`,
		"epic_clearout":        `SELECT id FROM epic WHERE clearout_id = ?`,
		"subtask_ticket":       `DELETE FROM subtask WHERE ticket_id = ?`,
		"agent_session_ticket": `SELECT id FROM agent_session WHERE ticket_id = ?`,
		"activity_epic":        `UPDATE activity SET epic_id = NULL WHERE epic_id = ?`,
		"ticket_description":   `SELECT id FROM ticket WHERE description_blob = ?`,
		"comment_body":         `SELECT id FROM comment WHERE body_blob = ?`,
	} {
		var id, parent, unused int
		var plan string
		if err := pool.QueryRowContext(context.Background(), `EXPLAIN QUERY PLAN `+query, 1).Scan(&id, &parent, &unused, &plan); err != nil {
			t.Fatalf("explain %s: %v", query, err)
		}
		if !strings.Contains(plan, "INDEX "+index) {
			t.Errorf("plan of %q = %q, want the index %s", query, plan, index)
		}
	}
}
