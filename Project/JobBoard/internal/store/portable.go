package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	sqlite3 "modernc.org/sqlite/lib"
)

type ColumnKind int

const (
	ColumnInteger ColumnKind = iota
	ColumnText
	ColumnID
	ColumnReference
	ColumnHash
	ColumnJSON
	ColumnTime
	ColumnInstanceTime
)

type PortableColumn struct {
	Name   string
	Kind   ColumnKind
	Target string
}

type PortableTable struct {
	Name     string
	Columns  []PortableColumn
	LeftOut  []string
	KeepsIDs bool

	order       string
	boardFilter string
}

type Row map[string]any

var ErrRowRefused = errors.New("the database refused the row")

const ticketsOfBoard = "ticket_id IN (SELECT id FROM ticket WHERE board_id = ?)"

func integer(name string) PortableColumn { return PortableColumn{Name: name, Kind: ColumnInteger} }
func text(name string) PortableColumn    { return PortableColumn{Name: name, Kind: ColumnText} }
func jsonText(name string) PortableColumn {
	return PortableColumn{Name: name, Kind: ColumnJSON}
}
func wallClock(name string) PortableColumn { return PortableColumn{Name: name, Kind: ColumnTime} }
func instanceClock(name string) PortableColumn {
	return PortableColumn{Name: name, Kind: ColumnInstanceTime}
}
func reference(name, target string) PortableColumn {
	return PortableColumn{Name: name, Kind: ColumnReference, Target: target}
}
func textHash(name string) PortableColumn {
	return PortableColumn{Name: name, Kind: ColumnHash, Target: "text_blob"}
}

var ownID = PortableColumn{Name: "id", Kind: ColumnID}

var portableTables = []PortableTable{
	{
		Name:    "ai_product",
		Columns: []PortableColumn{ownID, text("product_key"), text("display_name"), jsonText("detect"), text("source"), text("state"), wallClock("updated_at")},
		LeftOut: []string{"updated_by"},
	},
	{
		Name:    "ai_model",
		Columns: []PortableColumn{ownID, reference("product_id", "ai_product"), text("model_key"), text("display_name"), text("source"), text("state"), wallClock("updated_at")},
		LeftOut: []string{"updated_by"},
	},
	{
		Name: "account",
		Columns: []PortableColumn{
			ownID, text("name"), text("display_name"), text("kind"), reference("agent_product_id", "ai_product"), text("state"),
			wallClock("disabled_at"), reference("disabled_by", "account"), text("disabled_reason"), wallClock("last_active_at"),
			wallClock("created_at"), reference("created_by", "account"),
		},
		LeftOut: []string{"name_skeleton", "last_active_itime", "enrolled_via", "invited_via"},
	},
	{
		Name:    "text_blob",
		Columns: []PortableColumn{{Name: "hash", Kind: ColumnHash}, text("content"), wallClock("created_at")},
		order:   "hash",
	},
	{
		Name: "board",
		Columns: []PortableColumn{
			ownID, text("key"), text("name"), text("default_branch"), text("repo_host"), text("repo_owner"), text("repo_name"), integer("repo_github_id"),
			integer("next_ticket_number"), integer("next_epic_number"), wallClock("archived_at"), reference("archived_by", "account"),
			wallClock("deleted_at"), reference("deleted_by", "account"), wallClock("created_at"), reference("created_by", "account"),
			wallClock("updated_at"), reference("updated_by", "account"),
		},
		LeftOut:     []string{"event_seq", "last_pr_sync_at"},
		boardFilter: "id = ?",
	},
	{
		Name:        "board_key_reservation",
		Columns:     []PortableColumn{text("key"), reference("board_id", "board"), wallClock("reserved_at")},
		order:       "key",
		boardFilter: "board_id = ?",
	},
	{
		Name:        "board_member",
		Columns:     []PortableColumn{reference("board_id", "board"), reference("account_id", "account"), integer("triage"), wallClock("added_at"), reference("added_by", "account")},
		order:       "board_id, account_id",
		boardFilter: "board_id = ?",
	},
	{
		Name:        "instance_setting",
		Columns:     []PortableColumn{text("key"), jsonText("value"), wallClock("updated_at"), reference("updated_by", "account")},
		order:       "key",
		boardFilter: "? < 0",
	},
	{
		Name:        "board_setting",
		Columns:     []PortableColumn{reference("board_id", "board"), text("key"), jsonText("value"), wallClock("updated_at"), reference("updated_by", "account")},
		order:       "board_id, key",
		boardFilter: "board_id = ?",
	},
	{
		Name: "clearout",
		Columns: []PortableColumn{
			ownID, reference("board_id", "board"), wallClock("closed_before_at"), integer("ticket_count"), integer("epic_count"), wallClock("created_at"),
			reference("created_by", "account"), instanceClock("purge_after_itime"), wallClock("undone_at"), reference("undone_by", "account"), wallClock("purged_at"),
		},
		LeftOut:     []string{"step_up_id", "backup_id"},
		boardFilter: "board_id = ?",
	},
	{
		Name: "pull_request",
		Columns: []PortableColumn{
			ownID, integer("repo_github_id"), integer("number"), text("url"), text("state"), integer("draft"), text("review_decision"), text("checks_status"),
			text("head_ref"), text("base_ref"), integer("head_from_fork"), wallClock("github_updated_at"), wallClock("synced_at"),
		},
		LeftOut: []string{"etag", "last_error", "retry_after_at"},
	},
	{
		Name:        "label",
		Columns:     []PortableColumn{ownID, reference("board_id", "board"), text("name"), wallClock("created_at"), reference("created_by", "account")},
		boardFilter: "board_id = ?",
	},
	{
		Name: "epic",
		Columns: []PortableColumn{
			ownID, reference("board_id", "board"), integer("number"), text("title"), textHash("description_blob"), text("colour"), text("branch"), text("base_branch"),
			reference("merge_ticket_id", "ticket"), text("state"), integer("revision"), wallClock("closed_at"), reference("closed_by", "account"),
			reference("clearout_id", "clearout"), wallClock("created_at"), reference("created_by", "account"), wallClock("updated_at"), reference("updated_by", "account"),
		},
		boardFilter: "board_id = ?",
	},
	{
		Name: "ticket",
		Columns: []PortableColumn{
			ownID, reference("board_id", "board"), integer("number"), text("title"), textHash("description_blob"), text("stage"), integer("closed"), text("close_reason"),
			integer("priority"), text("rank"), reference("assignee_id", "account"), reference("author_id", "account"), reference("epic_id", "epic"),
			integer("is_merge_ticket"), text("branch"), text("base_branch"), text("base_branch_source"), reference("ai_product_id", "ai_product"),
			reference("ai_model_id", "ai_model"), wallClock("review_entered_at"), wallClock("agent_approved_at"), reference("agent_approved_by", "account"),
			integer("attention"), text("attention_reason"), wallClock("approved_at"), reference("approved_by", "account"), integer("revision"),
			wallClock("done_at"), instanceClock("done_itime"), wallClock("closed_at"), reference("closed_by", "account"), reference("clearout_id", "clearout"),
			wallClock("created_at"), reference("created_by", "account"), wallClock("updated_at"), reference("updated_by", "account"),
		},
		LeftOut:     []string{"unfinished_blockers"},
		boardFilter: "board_id = ?",
	},
	{
		Name:        "ticket_label",
		Columns:     []PortableColumn{reference("ticket_id", "ticket"), reference("label_id", "label"), wallClock("added_at"), reference("added_by", "account")},
		order:       "ticket_id, label_id",
		boardFilter: ticketsOfBoard,
	},
	{
		Name:     "subtask",
		KeepsIDs: true,
		Columns: []PortableColumn{
			ownID, reference("ticket_id", "ticket"), text("text"), integer("done"), text("position"), wallClock("created_at"), reference("created_by", "account"),
			wallClock("updated_at"), reference("updated_by", "account"),
		},
		boardFilter: ticketsOfBoard,
	},
	{
		Name:     "ticket_link",
		KeepsIDs: true,
		Columns: []PortableColumn{
			ownID, reference("ticket_id", "ticket"), text("kind"), text("value"), reference("pull_request_id", "pull_request"), wallClock("created_at"), reference("created_by", "account"),
		},
		boardFilter: ticketsOfBoard,
	},
	{
		Name: "dependency",
		Columns: []PortableColumn{
			reference("ticket_id", "ticket"), reference("blocker_id", "ticket"), reference("board_id", "board"), integer("automatic"), wallClock("created_at"), reference("created_by", "account"),
		},
		order:       "ticket_id, blocker_id",
		boardFilter: "board_id = ?",
	},
	{
		Name: "comment",
		Columns: []PortableColumn{
			ownID, reference("ticket_id", "ticket"), reference("account_id", "account"), textHash("body_blob"), integer("revision"), wallClock("created_at"), wallClock("edited_at"),
			wallClock("removed_at"), reference("removed_by", "account"), wallClock("redacted_at"), reference("redacted_by", "account"), text("redaction_reason"),
		},
		boardFilter: ticketsOfBoard,
	},
	{
		Name: "claim",
		Columns: []PortableColumn{
			reference("ticket_id", "ticket"), reference("board_id", "board"), reference("account_id", "account"), text("kind"), wallClock("claimed_at"),
			instanceClock("last_seen_itime"), wallClock("last_seen_at"), reference("taken_over_from", "account"),
		},
		LeftOut:     []string{"agent_session_id", "epoch"},
		order:       "ticket_id",
		boardFilter: "board_id = ?",
	},
	{
		Name: "review_claim",
		Columns: []PortableColumn{
			reference("ticket_id", "ticket"), reference("board_id", "board"), reference("account_id", "account"), wallClock("claimed_at"),
			instanceClock("last_seen_itime"), wallClock("last_seen_at"),
		},
		LeftOut:     []string{"agent_session_id", "epoch"},
		order:       "ticket_id",
		boardFilter: "board_id = ?",
	},
	{
		Name: "activity",
		Columns: []PortableColumn{
			ownID, reference("board_id", "board"), reference("ticket_id", "ticket"), reference("epic_id", "epic"), wallClock("at"), reference("actor_id", "account"),
			text("interface"), text("action"), text("field"), jsonText("old_value"), jsonText("new_value"), text("message"), wallClock("redacted_at"), reference("redacted_by", "account"),
		},
		LeftOut:     []string{"token_id", "session_id"},
		boardFilter: "board_id = ?",
	},
}

var tablesNotExported = []string{
	"schema_migration", "instance", "passkey", "api_token", "web_session", "invitation", "cli_signin", "enrollment_credential", "worktree", "step_up",
	"agent_session", "board_event", "idempotency_key", "github_state", "backup", "ticket_fts",
	"security_event", "revoked_credential", "account_state", "counter_high_water",
}

func PortableTables() []PortableTable {
	return slices.Clone(portableTables)
}

func TablesNotExported() []string {
	return slices.Clone(tablesNotExported)
}

func (t PortableTable) columnNames() string {
	names := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		names[i] = c.Name
	}
	return strings.Join(names, ", ")
}

func (t PortableTable) EachRow(ctx context.Context, q *Queries, boardID int64, fn func(Row) error) (err error) {
	query, args := "SELECT "+t.columnNames()+" FROM "+t.Name, []any{}
	if boardID != 0 && t.boardFilter != "" {
		query, args = query+" WHERE "+t.boardFilter, append(args, boardID)
	}
	order := t.order
	if order == "" {
		order = "id"
	}
	rows, err := q.Connection().QueryContext(ctx, query+" ORDER BY "+order, args...)
	if err != nil {
		return fmt.Errorf("store: read %s: %w", t.Name, err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	values, targets := make([]any, len(t.Columns)), make([]any, len(t.Columns))
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return fmt.Errorf("store: read %s: %w", t.Name, err)
		}
		row := Row{}
		for i, c := range t.Columns {
			if values[i] != nil {
				row[c.Name] = values[i]
			}
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: read %s: %w", t.Name, err)
	}
	return nil
}

func (t PortableTable) HighestID(ctx context.Context, q *Queries) (int64, error) {
	if !slices.Contains(t.Columns, ownID) {
		return 0, nil
	}
	var highest int64
	query := "SELECT MAX(COALESCE((SELECT MAX(id) FROM " + t.Name + "), 0), COALESCE((SELECT seq FROM sqlite_sequence WHERE name = ?), 0))"
	if err := q.Connection().QueryRowContext(ctx, query, t.Name).Scan(&highest); err != nil {
		return 0, fmt.Errorf("store: read the last ID of %s: %w", t.Name, err)
	}
	return highest, nil
}

func (t PortableTable) RaiseLastID(ctx context.Context, q *Queries, id int64) error {
	if !t.KeepsIDs {
		return fmt.Errorf("store: %s does not keep its last ID", t.Name)
	}
	changed, err := q.Connection().ExecContext(ctx, "UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = ?", id, t.Name)
	if err != nil {
		return fmt.Errorf("store: raise the last ID of %s: %w", t.Name, err)
	}
	if n, err := changed.RowsAffected(); err != nil || n > 0 {
		return err
	}
	if _, err := q.Connection().ExecContext(ctx, "INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)", t.Name, id); err != nil {
		return fmt.Errorf("store: raise the last ID of %s: %w", t.Name, err)
	}
	return nil
}

type RowInserter struct {
	table   string
	columns []string
	insert  *sql.Stmt
}

func (t PortableTable) Inserter(ctx context.Context, q *Queries, filled ...string) (*RowInserter, error) {
	columns := slices.Clone(filled)
	for _, c := range t.Columns {
		columns = append(columns, c.Name)
	}
	for _, name := range filled {
		if !slices.Contains(t.LeftOut, name) {
			return nil, fmt.Errorf("store: %s has no left-out column %q", t.Name, name)
		}
	}
	query := "INSERT INTO " + t.Name + " (" + strings.Join(columns, ", ") + ") VALUES (?" + strings.Repeat(", ?", len(columns)-1) + ")"
	insert, err := q.Connection().PrepareContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("store: insert into %s: %w", t.Name, err)
	}
	return &RowInserter{table: t.Name, columns: columns, insert: insert}, nil
}

func (r *RowInserter) Insert(ctx context.Context, row Row) error {
	values := make([]any, len(r.columns))
	for i, name := range r.columns {
		values[i] = row[name]
	}
	_, err := r.insert.ExecContext(ctx, values...)
	switch sqliteCode(err) {
	case sqlite3.SQLITE_CONSTRAINT, sqlite3.SQLITE_MISMATCH:
		return fmt.Errorf("%w: %w", ErrRowRefused, err)
	}
	if err != nil {
		return fmt.Errorf("store: insert into %s: %w", r.table, err)
	}
	return nil
}

func (r *RowInserter) Close() error {
	return r.insert.Close()
}

func DeferReferences(ctx context.Context, q *Queries) error {
	if _, err := q.Connection().ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return fmt.Errorf("store: defer the foreign keys: %w", err)
	}
	return nil
}

func CheckReferences(ctx context.Context, q *Queries) (err error) {
	rows, err := q.Connection().QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("store: check the foreign keys: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if rows.Next() {
		var table, parent string
		var row sql.NullInt64
		var key int64
		if err := rows.Scan(&table, &row, &parent, &key); err != nil {
			return fmt.Errorf("store: check the foreign keys: %w", err)
		}
		return fmt.Errorf("%w: a row of %s names a row of %s that does not exist", ErrRowRefused, table, parent)
	}
	return rows.Err()
}
