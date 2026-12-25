package redact

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const (
	leaked    = "the password is zanzibar"
	reason    = "leaked token"
	tombstone = "redacted by alice, reason: leaked token"
)

type fixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	stepUps *stepup.Service
	tickets *ticket.Service
	mu      sync.Mutex
	now     time.Time
	alice   auth.Principal
	robot   auth.Principal
	bob     auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{
		t:     t,
		st:    st,
		now:   time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
		alice: auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull},
		robot: auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull},
		bob:   auth.Principal{AccountID: 3, Kind: auth.KindHuman, Name: "bob", Scope: auth.ScopeFull},
	}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1), (3, 'bob', 'bob', 'human', 1)`)
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 2, 1)`)
	pipeline := write.New(st, f.clock)
	f.stepUps = stepup.New(st)
	f.stepUps.Now = f.clock
	f.tickets = ticket.New(st, pipeline, func() int64 { return 5000 })
	f.svc = New(st, pipeline, f.stepUps)
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(time.Millisecond)
	return f.now
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) meta(key string) write.Meta {
	return write.Meta{Interface: write.InterfaceAPI, RequestKey: key, RequestHash: write.TextHash(key)}
}

func (f *fixture) by(p auth.Principal, key string) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: f.meta(key)}
}

func (f *fixture) create(title, description string) ticket.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Create(context.Background(), f.by(f.robot, "create "+title), "GJ", ticket.Fields{Title: title, Description: description})
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func (f *fixture) edit(ref string, patch ticket.Patch) ticket.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Edit(context.Background(), ticket.Actor{Principal: f.alice}, ref, patch, f.show(ref).Revision)
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func (f *fixture) show(ref string) ticket.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Show(context.Background(), f.alice.AccountID, ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func (f *fixture) comment(ref, key, body string) ticket.Comment {
	f.t.Helper()
	c, err := f.tickets.AddComment(context.Background(), f.by(f.robot, key), ref, ticket.CommentText{Body: body})
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) call(p auth.Principal, stepUpID string, target Target) (Redaction, error) {
	return f.svc.Redact(context.Background(), Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID}, target, " "+reason+" ")
}

func (f *fixture) approve(err error) string {
	f.t.Helper()
	wantCode(f.t, err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	if d.StepUpID == "" {
		f.t.Fatalf("details = %+v", d)
	}
	now := f.clock()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 1, ?, ?, ?)`,
		now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, session); err != nil {
		f.t.Fatal(err)
	}
	return d.StepUpID
}

func (f *fixture) redact(target Target) Redaction {
	f.t.Helper()
	_, err := f.call(f.alice, "", target)
	r, err := f.call(f.alice, f.approve(err), target)
	if err != nil {
		f.t.Fatalf("Redact(%+v): %v", target, err)
	}
	return r
}

func (f *fixture) redactEvents() []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		for _, e := range events {
			if e.Event == Action {
				out = append(out, e)
			}
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) indexed(word string) bool {
	f.t.Helper()
	return f.count(`SELECT COUNT(*) FROM ticket_fts WHERE ticket_fts MATCH ?`, word) > 0
}

func (f *fixture) wantNotInRawIndex(term string) {
	f.t.Helper()
	if n := f.count(`SELECT COUNT(*) FROM ticket_fts_data WHERE instr(block, CAST(? AS BLOB)) > 0`, term); n != 0 {
		f.t.Errorf("%d raw index blocks still hold %q", n, term)
	}
	path := filepath.Join(f.t.TempDir(), "copy.db")
	f.exec(`VACUUM INTO ?`, path)
	copied, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		f.t.Fatal(err)
	}
	if bytes.Contains(copied, []byte(term)) {
		f.t.Errorf("a new copy of the database holds %q", term)
	}
}

func (f *fixture) stored(text string) bool {
	f.t.Helper()
	return f.count(`SELECT COUNT(*) FROM text_blob WHERE instr(content, ?) > 0`, text) > 0
}

func (f *fixture) wantGone(text string) {
	f.t.Helper()
	hash := hash(text)
	for _, c := range []struct{ table, columns string }{
		{"text_blob", "content"},
		{"activity", "coalesce(old_value, '') || coalesce(new_value, '') || coalesce(message, '')"},
		{"board_event", "change"},
		{"idempotency_key", "response"},
	} {
		query := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE instr(%s, ?) > 0 OR instr(%s, ?) > 0`, c.table, c.columns, c.columns)
		if n := f.count(query, text, hash); n != 0 {
			f.t.Errorf("%d rows of %s still hold %q or its hash", n, c.table, text)
		}
	}
	for _, e := range f.redactEvents() {
		if strings.Contains(string(e.Details), text) || strings.Contains(string(e.Details), hash[:12]) {
			f.t.Errorf("security event holds the content: %s", e.Details)
		}
	}
}

func (f *fixture) entries(actions string) []int64 {
	f.t.Helper()
	rows, err := f.st.Task.Reader.Query(`SELECT id FROM activity WHERE action GLOB ? ORDER BY id`, actions)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return ids
}

func (f *fixture) wantTombstones(ids []int64) {
	f.t.Helper()
	for _, id := range ids {
		n := f.count(`SELECT COUNT(*) FROM activity WHERE id = ? AND message = ? AND redacted_at IS NOT NULL AND redacted_by = 1
			AND coalesce(old_value, ?) = ? AND coalesce(new_value, ?) = ?`, id, tombstone, `"`+tombstone+`"`, `"`+tombstone+`"`, `"`+tombstone+`"`, `"`+tombstone+`"`)
		if n != 1 {
			f.t.Errorf("history entry %d is not a tombstone", id)
		}
	}
}

func hash(text string) string {
	return hex.EncodeToString(write.TextHash(text))
}

func ptr(s string) *string {
	return &s
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error = %v (%s), want %s", err, got, code)
	}
}

func TestRedactCommentRemovesEveryVersion(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	if _, err := f.tickets.EditComment(context.Background(), f.by(f.robot, "edit"), c.ID, ticket.CommentText{Body: "the password was quagga"}, 1); err != nil {
		t.Fatal(err)
	}
	history := f.entries("comment.*")
	kept := f.comment("GJ-1", "other", "see you at the okapi")
	if !f.indexed("quagga") {
		t.Fatal("the comment is not indexed before the redaction")
	}
	r := f.redact(Target{Kind: Comment, ID: c.ID})
	if r.Kind != Comment || r.ID != c.ID || r.Ticket != "GJ-1" || r.Tombstone != tombstone || r.Reason != reason || r.RedactedBy != "alice" || r.RedactedAt.IsZero() || len(history) != 2 || !slices.Equal(r.Entries, history) {
		t.Errorf("redaction = %+v, want entries %v", r, history)
	}
	f.wantGone(leaked)
	f.wantGone("the password was quagga")
	f.wantTombstones(history)
	if f.indexed("quagga") || f.indexed("zanzibar") || !f.indexed("okapi") {
		t.Error("the search index does not match the redacted comments")
	}
	shown := f.show("GJ-1").CommentPage.Comments
	if got := shown[0]; got.Body != tombstone || got.RedactedBy != "alice" || got.RedactionReason != reason || got.RedactedAt.IsZero() || got.Revision != 3 || got.Author != "robot" {
		t.Errorf("shown = %+v", got)
	}
	if shown[1] != kept {
		t.Errorf("another comment changed: %+v", shown[1])
	}
	_, err := f.call(f.alice, "", Target{Kind: Comment, ID: c.ID})
	wantCode(t, err, contract.Conflict)
}

func TestRedactedWordsLeaveTheRawSearchIndex(t *testing.T) {
	const word, term = "zq9k3v7hunter2secretvalue", "hunter2secretvalue"
	for name, target := range map[string]func(f *fixture) Target{
		"comment": func(f *fixture) Target {
			return Target{Kind: Comment, ID: f.comment("GJ-1", "add", word).ID}
		},
		"removed comment": func(f *fixture) Target {
			c := f.comment("GJ-1", "add", word)
			if _, err := f.tickets.RemoveComment(context.Background(), f.by(f.robot, "remove"), c.ID); err != nil {
				f.t.Fatal(err)
			}
			return Target{Kind: Comment, ID: c.ID}
		},
		"current description": func(f *fixture) Target {
			f.edit("GJ-1", ticket.Patch{Description: ptr(word)})
			return Target{Kind: Description, Ticket: "GJ-1"}
		},
		"earlier description": func(f *fixture) Target {
			f.edit("GJ-1", ticket.Patch{Description: ptr(word)})
			f.redact(Target{Kind: Comment, ID: f.comment("GJ-2", "other", "unrelated").ID})
			f.edit("GJ-1", ticket.Patch{Description: ptr("clean text")})
			return Target{Kind: Description, Ticket: "GJ-1", Version: hash(word)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.create("Work", "")
			f.create("Other", "see you at the okapi")
			chosen := target(f)
			if f.count(`SELECT COUNT(*) FROM ticket_fts_data WHERE instr(block, CAST(? AS BLOB)) > 0`, term) == 0 {
				t.Fatal("the raw index does not hold the word before the redaction")
			}
			f.redact(chosen)
			f.wantNotInRawIndex(term)
			if !f.indexed("okapi") {
				t.Error("another ticket is no longer searchable")
			}
		})
	}
}

func TestRedactRemovedComment(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	if _, err := f.tickets.RemoveComment(context.Background(), f.by(f.robot, "remove"), c.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.redact(Target{Kind: Comment, ID: c.ID}); len(r.Entries) != 2 {
		t.Errorf("entries = %v, want the add and the removal", r.Entries)
	}
	f.wantGone(leaked)
	if got := f.show("GJ-1").CommentPage.Comments[0]; got.Body != tombstone || got.RemovedBy != "robot" {
		t.Errorf("shown = %+v", got)
	}
}

func TestTextInUseElsewhereIsKept(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "thanks")
	first := f.comment("GJ-1", "one", "thanks")
	second := f.comment("GJ-1", "two", "thanks")
	f.redact(Target{Kind: Comment, ID: first.ID})
	if got := f.show("GJ-1"); got.CommentPage.Comments[1] != second || got.Description != "thanks" {
		t.Errorf("shown = %+v", got)
	}
	f.redact(Target{Kind: Comment, ID: second.ID})
	if !f.stored("thanks") {
		t.Error("the description's text was deleted with the comments")
	}
	f.redact(Target{Kind: Description, Ticket: "GJ-1"})
	f.wantGone("thanks")
}

func TestRedactCurrentDescription(t *testing.T) {
	f := newFixture(t)
	before := f.create("Work", leaked)
	r := f.redact(Target{Kind: Description, Ticket: "gj-1"})
	if r.Kind != Description || r.Ticket != "GJ-1" || r.ID != 0 || len(r.Entries) != 1 {
		t.Errorf("redaction = %+v", r)
	}
	f.wantGone(leaked)
	f.wantTombstones(r.Entries)
	if f.indexed("zanzibar") || !f.indexed("tombstone OR redacted") {
		t.Error("the search index does not hold the tombstone in place of the description")
	}
	after := f.show("GJ-1")
	if after.Description != tombstone || after.Title != "Work" || after.Revision != before.Revision+1 || after.UpdatedBy != "alice" {
		t.Errorf("shown = %+v", after)
	}
	_, err := f.tickets.Edit(context.Background(), ticket.Actor{Principal: f.robot}, "GJ-1", ticket.Patch{Description: ptr(leaked)}, before.Revision)
	wantCode(t, err, contract.Conflict)
}

func TestRedactEarlierDescriptionKeepsTheCurrentOne(t *testing.T) {
	f := newFixture(t)
	f.create("Work", leaked)
	f.edit("GJ-1", ticket.Patch{Description: ptr("clean text")})
	f.edit("GJ-1", ticket.Patch{Priority: ptr("low")})
	before := f.show("GJ-1")
	r := f.redact(Target{Kind: Description, Ticket: "GJ-1", Version: strings.ToUpper(hash(leaked))})
	if len(r.Entries) != 2 {
		t.Errorf("entries = %v, want the creation and the edit", r.Entries)
	}
	f.wantGone(leaked)
	after := f.show("GJ-1")
	if after.Description != "clean text" || after.Revision != before.Revision {
		t.Errorf("shown = %+v", after)
	}
	_, err := f.call(f.alice, "", Target{Kind: Description, Ticket: "GJ-1", Version: hash(leaked)})
	wantCode(t, err, contract.NotFound)
}

func TestStepUpIsForTheVersionItWasAskedFor(t *testing.T) {
	f := newFixture(t)
	f.create("Work", leaked)
	target := Target{Kind: Description, Ticket: "GJ-1"}
	_, err := f.call(f.alice, "", target)
	id := f.approve(err)
	f.edit("GJ-1", ticket.Patch{Description: ptr("clean text")})
	_, err = f.call(f.alice, id, target)
	wantCode(t, err, contract.StepUpRequired)
	if got := f.show("GJ-1").Description; got != "clean text" {
		t.Errorf("description = %q", got)
	}
}

func TestRedactEpicDescription(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (?, ?, 1)`, write.TextHash(leaked), leaked)
	f.exec(`INSERT INTO epic (id, board_id, number, title, description_blob, created_at, updated_at) VALUES (9, 1, 3, 'Epic', ?, 1, 1)`, write.TextHash(leaked))
	f.exec(`INSERT INTO activity (id, board_id, epic_id, at, interface, action, new_value) VALUES (50, 1, 9, 1, 'api', 'epic.create', ?)`, `{"description":{"blob":"`+hash(leaked)+`"}}`)
	r := f.redact(Target{Kind: Description, Epic: "gj-e3"})
	if r.Epic != "GJ-E3" || r.Ticket != "" || !slices.Equal(r.Entries, []int64{50}) {
		t.Errorf("redaction = %+v", r)
	}
	f.wantGone(leaked)
	if n := f.count(`SELECT COUNT(*) FROM epic e JOIN text_blob b ON b.hash = e.description_blob WHERE e.id = 9 AND e.revision = 2 AND b.content = ?`, tombstone); n != 1 {
		t.Error("the epic's description is not the tombstone")
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE entity = 'epic' AND entity_id = 9`); n != 1 {
		t.Errorf("epic events = %d, want 1", n)
	}
}

func (f *fixture) epics() *epic.Service {
	return epic.New(f.st, write.New(f.st, f.clock), f.tickets, f.stepUps)
}

func TestRedactTheDescriptionOfALiveEpic(t *testing.T) {
	f := newFixture(t)
	ctx, epics := context.Background(), f.epics()
	if _, err := epics.Create(ctx, f.by(f.robot, "create"), "GJ", epic.Fields{Title: "Login", Description: leaked}); err != nil {
		t.Fatal(err)
	}
	if _, err := epics.Edit(ctx, f.by(f.robot, "recolour"), "GJ-E1", epic.Patch{Colour: ptr("red")}, 0); err != nil {
		t.Fatal(err)
	}
	if r := f.redact(Target{Kind: Description, Epic: "GJ-E1"}); !slices.Equal(r.Entries, f.entries("epic.create")) {
		t.Errorf("redaction = %+v", r)
	}
	f.wantGone(leaked)
	e, err := epics.Show(ctx, f.alice.AccountID, "GJ-E1")
	if err != nil || e.Description != tombstone || e.Revision != 3 || e.UpdatedBy != "alice" {
		t.Errorf("after the redaction = %+v (%v)", e, err)
	}
	_, err = epics.Edit(ctx, f.by(f.robot, "stale"), "GJ-E1", epic.Patch{Description: ptr(leaked)}, 2)
	wantCode(t, err, contract.Conflict)
	if e, err = epics.Edit(ctx, f.by(f.robot, "fresh"), "GJ-E1", epic.Patch{Description: ptr("clean")}, 3); err != nil || e.Description != "clean" {
		t.Errorf("edited = %+v (%v)", e, err)
	}
}

func TestRedactingATicketTellsItsEpic(t *testing.T) {
	f := newFixture(t)
	ctx, epics := context.Background(), f.epics()
	for _, title := range []string{"First", "Now"} {
		if _, err := epics.Create(ctx, f.by(f.robot, title), "GJ", epic.Fields{Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := f.tickets.Create(ctx, f.by(f.robot, "ticket"), "GJ", ticket.Fields{Title: "Work", Description: leaked, Epic: "GJ-E1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := epics.SetTicketEpic(ctx, f.by(f.robot, "move"), tk.Ref, "GJ-E2"); err != nil {
		t.Fatal(err)
	}
	f.edit(tk.Ref, ticket.Patch{Priority: ptr("low")})
	entries := f.entries("ticket.*")
	for _, target := range []Target{{Kind: Description, Ticket: tk.Ref}, {Kind: Activity, ID: entries[1]}, {Kind: Activity, ID: entries[2]}} {
		f.redact(target)
		if n := f.count(`SELECT json_extract(change, '$.epic_id') FROM board_event WHERE entity = 'ticket' ORDER BY seq DESC LIMIT 1`); n != 2 {
			t.Errorf("the event of %+v names epic %d, want the ticket's epic 2", target, n)
		}
	}
}

func TestRedactTheHistoryOfADeletedEpic(t *testing.T) {
	f := newFixture(t)
	ctx, epics := context.Background(), f.epics()
	if _, err := epics.Create(ctx, f.by(f.robot, "create"), "GJ", epic.Fields{Title: "Login", Description: leaked}); err != nil {
		t.Fatal(err)
	}
	if _, err := epics.Close(ctx, f.by(f.robot, "close"), "GJ-E1", false); err != nil {
		t.Fatal(err)
	}
	if e, err := epics.Delete(ctx, f.by(f.robot, "delete"), "GJ-E1"); err != nil || e.Description != "" {
		t.Fatalf("deleted = %+v (%v)", e, err)
	}
	f.redact(Target{Kind: Activity, ID: f.entries("epic.create")[0]})
	f.wantGone(leaked)
}

func TestRedactHistoryEntry(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	f.edit("GJ-1", ticket.Patch{Title: ptr("about zanzibar")})
	f.edit("GJ-1", ticket.Patch{Title: ptr("Work again")})
	ids := f.entries("ticket.edit")
	for _, id := range ids {
		if r := f.redact(Target{Kind: Activity, ID: id}); r.Ticket != "GJ-1" || !slices.Equal(r.Entries, []int64{id}) {
			t.Errorf("redaction = %+v", r)
		}
	}
	f.wantTombstones(ids)
	f.wantGone("about zanzibar")
	if got := f.show("GJ-1").Title; got != "Work again" {
		t.Errorf("title = %q", got)
	}
	_, err := f.call(f.alice, "", Target{Kind: Activity, ID: ids[0]})
	wantCode(t, err, contract.Conflict)
}

func TestRedactInstanceEntry(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO activity (id, at, interface, action, new_value, message) VALUES (50, 1, 'api', 'account.create', '{"name":"zanzibar"}', 'Created zanzibar')`)
	if r := f.redact(Target{Kind: Activity, ID: 50}); r.Ticket != "" || r.Epic != "" {
		t.Errorf("redaction = %+v", r)
	}
	f.wantTombstones([]int64{50})
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != 0 {
		t.Errorf("board events = %d, want none", n)
	}
}

func TestRedactionIsRecorded(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	r := f.redact(Target{Kind: Comment, ID: c.ID})
	events := f.redactEvents()
	if len(events) != 1 {
		t.Fatalf("security events = %+v, want one", events)
	}
	want := fmt.Sprintf(`{"target":"comment","id":%d,"ticket":"GJ-1","activity":[%d]}`, c.ID, r.Entries[0])
	if e := events[0]; e.AccountID != 1 || e.AccountName != "alice" || e.BoardKey != "GJ" || e.Interface != "api" || string(e.Details) != want {
		t.Errorf("security event = %+v %s, want %s", e, e.Details, want)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'redact' AND ticket_id = 1 AND actor_id = 1 AND field = 'comment' AND message LIKE 'Redacted comment 1 by robot on GJ-1%reason: leaked token'`); n != 1 {
		t.Errorf("redact entries = %d, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE entity = 'comment' AND entity_id = ? AND json_extract(change, '$.redacted_by') = 'alice' AND json_extract(change, '$.ticket_id') = 1`, c.ID); n != 1 {
		t.Errorf("redaction events = %d, want 1", n)
	}
}

func TestAnEarlierRequestIsNeitherReplayedNorRunAgain(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	f.redact(Target{Kind: Comment, ID: c.ID})
	_, err := f.tickets.AddComment(context.Background(), f.by(f.robot, "add"), "GJ-1", ticket.CommentText{Body: leaked})
	if !errors.Is(err, write.ErrRequestKeyReused) {
		t.Errorf("retry = %v, want %v", err, write.ErrRequestKeyReused)
	}
	f.wantGone(leaked)
}

func TestRepeatedRedactionReturnsTheStoredResult(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	target := Target{Kind: Comment, ID: c.ID}
	_, err := f.call(f.alice, "", target)
	actor := Actor{Principal: f.alice, Meta: f.meta("redact"), StepUpID: f.approve(err)}
	first, err := f.svc.Redact(context.Background(), actor, target, reason)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.svc.Redact(context.Background(), actor, target, reason)
	if err != nil || second.Tombstone != first.Tombstone || !second.RedactedAt.Equal(first.RedactedAt) {
		t.Errorf("second = %+v, %v, want %+v", second, err, first)
	}
	if n := len(f.redactEvents()); n != 1 {
		t.Errorf("security events = %d, want 1", n)
	}
}

func TestOnlyAnAdministeringHumanMayRedact(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	limited := f.alice
	limited.Scope = auth.ScopeNoAdmin
	target := Target{Kind: Comment, ID: c.ID}
	for _, who := range []auth.Principal{f.robot, limited} {
		_, err := f.call(who, "", target)
		wantCode(t, err, contract.Forbidden)
	}
	_, err := f.call(auth.Principal{}, "", target)
	wantCode(t, err, contract.IdentityNotResolved)
	if n := f.count(`SELECT COUNT(*) FROM step_up`); n != 0 {
		t.Errorf("step-ups = %d, want none", n)
	}
	if !f.stored(leaked) {
		t.Error("a refused redaction removed the content")
	}
}

func TestStepUpIsRequired(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c, other := f.comment("GJ-1", "add", leaked), f.comment("GJ-1", "other", "fine")
	_, err := f.call(f.alice, "", Target{Kind: Comment, ID: c.ID})
	wantCode(t, err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	_, err = f.call(f.alice, d.StepUpID, Target{Kind: Comment, ID: c.ID})
	wantCode(t, err, contract.StepUpRequired)
	request, err := f.stepUps.Get(context.Background(), 1, d.StepUpID)
	if err != nil {
		t.Fatal(err)
	}
	if request.Action != "redact" || string(request.Params) != fmt.Sprintf(`{"id":%d,"reason":"leaked token","type":"comment"}`, c.ID) || !strings.Contains(request.Description, "comment 1 by robot on GJ-1") || strings.Contains(request.Description, "zanzibar") {
		t.Errorf("step-up = %+v %s", request, request.Params)
	}
	_, err = f.call(f.alice, "", Target{Kind: Comment, ID: other.ID})
	_, err = f.call(f.alice, f.approve(err), Target{Kind: Comment, ID: c.ID})
	wantCode(t, err, contract.StepUpRequired)
	if !f.stored(leaked) || len(f.redactEvents()) != 0 {
		t.Error("an unconfirmed redaction had an effect")
	}
}

func TestFailedSecurityWriteKeepsTheContent(t *testing.T) {
	f := newFixture(t)
	f.create("Work", "")
	c := f.comment("GJ-1", "add", leaked)
	target := Target{Kind: Comment, ID: c.ID}
	_, err := f.call(f.alice, "", target)
	id := f.approve(err)
	if _, err := f.st.Security.Writer.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON security_event BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call(f.alice, id, target); err == nil {
		t.Fatal("the redaction went through without its security event")
	}
	if got := f.show("GJ-1").CommentPage.Comments[0]; got != c {
		t.Errorf("shown = %+v, want %+v", got, c)
	}
}

func TestInvisibleTargetsAreNotFound(t *testing.T) {
	f := newFixture(t)
	f.create("Work", leaked)
	c := f.comment("GJ-1", "add", leaked)
	entry := f.entries("ticket.create")[0]
	targets := []Target{{Kind: Comment, ID: c.ID}, {Kind: Activity, ID: entry}, {Kind: Description, Ticket: "GJ-1"}}
	for _, target := range targets {
		_, err := f.call(f.bob, "", target)
		wantCode(t, err, contract.NotFound)
	}
	for _, target := range []Target{
		{Kind: Comment, ID: 99},
		{Kind: Activity, ID: 99},
		{Kind: Description, Ticket: "GJ-99"},
		{Kind: Description, Epic: "GJ-E1"},
		{Kind: Description, Ticket: "GJ-1", Version: hash("never saved")},
	} {
		_, err := f.call(f.alice, "", target)
		wantCode(t, err, contract.NotFound)
	}
	f.create("Empty", "")
	_, err := f.call(f.alice, "", Target{Kind: Description, Ticket: "GJ-2"})
	wantCode(t, err, contract.NotFound)
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, created_by, purge_after_itime) VALUES (1, 1, 1, 0, 1, 1, 9)`)
	f.exec(`UPDATE ticket SET clearout_id = 1 WHERE number = 1`)
	for _, target := range targets {
		_, err := f.call(f.alice, "", target)
		wantCode(t, err, contract.NotFound)
	}
}

func TestBadInputIsRefused(t *testing.T) {
	f := newFixture(t)
	f.create("Work", leaked)
	for _, target := range []Target{
		{},
		{Kind: "title", ID: 1},
		{Kind: Comment},
		{Kind: Activity, ID: -1},
		{Kind: Comment, ID: 1, Ticket: "GJ-1"},
		{Kind: Description},
		{Kind: Description, ID: 1, Ticket: "GJ-1"},
		{Kind: Description, Ticket: "GJ-1", Epic: "GJ-E1"},
		{Kind: Description, Ticket: "nope"},
		{Kind: Description, Epic: "GJ-1"},
		{Kind: Description, Epic: "GJ-Ex"},
		{Kind: Description, Ticket: "GJ-1", Version: "abc"},
	} {
		_, err := f.call(f.alice, "", target)
		if contract.CodeOf(err) != contract.InvalidInput {
			t.Errorf("%+v: error = %v, want invalid_input", target, err)
		}
	}
	for text, code := range map[string]contract.Code{
		" ":                                contract.InvalidInput,
		"two\nlines":                       contract.InvalidInput,
		strings.Repeat("a", 201):           contract.TooLarge,
		"ghp_" + strings.Repeat("aB3", 12): contract.PossibleSecret,
	} {
		_, err := f.svc.Redact(context.Background(), Actor{Principal: f.alice}, Target{Kind: Description, Ticket: "GJ-1"}, text)
		if contract.CodeOf(err) != code {
			t.Errorf("reason %q: error = %v, want %s", text, err, code)
		}
	}
}
