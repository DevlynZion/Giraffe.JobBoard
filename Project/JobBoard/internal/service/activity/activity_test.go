package activity

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var (
	alice = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	robot = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	bob   = auth.Principal{AccountID: 3, Kind: auth.KindHuman, Name: "bob", Scope: auth.ScopeFull}
)

type fixture struct {
	t   *testing.T
	st  *store.Store
	svc *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, svc: New(st)}
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1), (3, 'bob', 'bob', 'human', 1)`)
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1), (2, 'OPS', 'Operations', 1, 1)`)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 2, 1), (2, 1, 1), (2, 3, 1)`)
	f.exec(`INSERT INTO epic (id, board_id, number, title, colour, created_at, updated_at) VALUES (31, 1, 1, 'E1', 'blue', 1, 1), (32, 1, 2, 'E2', 'blue', 1, 1)`)
	f.exec(`INSERT INTO ticket (id, board_id, number, title, stage, priority, "rank", base_branch_source, epic_id, created_at, updated_at)
VALUES (21, 1, 1, 'T1', 'ready', 2, 'a', 'board', 31, 1, 1), (22, 1, 2, 'T2', 'ready', 2, 'b', 'board', NULL, 1, 1), (23, 2, 1, 'O1', 'ready', 2, 'a', 'board', NULL, 1, 1)`)
	f.exec(`INSERT INTO activity (id, board_id, ticket_id, epic_id, at, actor_id, interface, action) VALUES
(1, 1, NULL, NULL, 1000, 1, 'web', 'board.create'),
(2, 1, NULL, 31, 1001, 1, 'web', 'epic.create'),
(3, 1, 21, 31, 1002, 2, 'cli', 'ticket.create'),
(4, 1, 22, NULL, 1003, 2, 'cli', 'ticket.create'),
(5, 2, 23, NULL, 1004, 3, 'web', 'ticket.create'),
(6, NULL, NULL, NULL, 1005, 1, 'web', 'account.create'),
(7, 1, 21, NULL, 1006, 1, 'api', 'ticket.edit'),
(8, 1, NULL, 31, 1007, 1, 'web', 'epic.edit')`)
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) list(p auth.Principal, filter Filter, page ticket.Page) ([]int64, string) {
	f.t.Helper()
	got, err := f.svc.List(context.Background(), p, "GJ", filter, page)
	if err != nil {
		f.t.Fatalf("List(%+v, %+v): %v", filter, page, err)
	}
	ids := make([]int64, 0, len(got.Entries))
	for _, e := range got.Entries {
		ids = append(ids, e.ID)
	}
	return ids, got.NextCursor
}

func TestFilters(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		by     auth.Principal
		filter Filter
		want   []int64
	}{
		"the board":                {alice, Filter{}, []int64{8, 7, 4, 3, 2, 1}},
		"an agent who is a member": {robot, Filter{}, []int64{8, 7, 4, 3, 2, 1}},
		"a ticket, any case":       {robot, Filter{Ticket: " gj-1 "}, []int64{7, 3}},
		"an epic's own entries":    {alice, Filter{Epic: "gj-e1"}, []int64{8, 2}},
		"an epic without entries":  {alice, Filter{Epic: "GJ-E2"}, []int64{}},
	} {
		if got, next := f.list(c.by, c.filter, ticket.Page{}); !slices.Equal(got, c.want) || next != "" {
			t.Errorf("%s: got %v, next %q, want %v", name, got, next, c.want)
		}
	}
}

func TestEntriesNameTheirPlaceAndActor(t *testing.T) {
	f := newFixture(t)
	const tombstone = "redacted by alice, reason: leak"
	f.exec(`INSERT INTO activity (id, board_id, ticket_id, at, interface, action, field, old_value, new_value, message) VALUES (9, 1, 21, 2000, 'system', 'claim.stale', 'column', '"in_progress"', '"ready"', 'Inactive')`)
	f.exec(`UPDATE activity SET new_value = ?, message = ?, redacted_at = 5, redacted_by = 1 WHERE id = 3`, `"`+tombstone+`"`, tombstone)
	got, err := f.svc.List(context.Background(), alice, " gj ", Filter{}, ticket.Page{})
	if err != nil || len(got.Entries) != 7 {
		t.Fatalf("List = %+v, %v", got, err)
	}
	system, ofEpic, redacted, ofBoard := got.Entries[0], got.Entries[1], got.Entries[4], got.Entries[6]
	if system.Actor != nil || system.Interface != "system" || system.Ticket != "GJ-1" || system.Field != "column" || string(system.OldValue) != `"in_progress"` ||
		string(system.NewValue) != `"ready"` || system.Message != "Inactive" || system.Redacted || !system.At.Equal(time.UnixMilli(2000)) {
		t.Errorf("system entry = %+v", system)
	}
	if ofEpic.Epic != "GJ-E1" || ofEpic.Ticket != "" || ofEpic.Actor == nil || *ofEpic.Actor != (ticket.Person{Name: "alice", Kind: "human"}) {
		t.Errorf("epic entry = %+v", ofEpic)
	}
	if !redacted.Redacted || redacted.Ticket != "GJ-1" || redacted.Epic != "" || redacted.Action != "ticket.create" || redacted.Actor.Name != "robot" ||
		redacted.OldValue != nil || string(redacted.NewValue) != `"`+tombstone+`"` || redacted.Message != tombstone {
		t.Errorf("redacted entry = %+v", redacted)
	}
	if ofBoard.Ticket != "" || ofBoard.Epic != "" || ofBoard.OldValue != nil || ofBoard.NewValue != nil {
		t.Errorf("board entry = %+v", ofBoard)
	}
}

func TestPagingGivesEveryEntryOnce(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		filter Filter
		want   []int64
	}{
		"board":  {Filter{}, []int64{8, 7, 4, 3, 2, 1}},
		"ticket": {Filter{Ticket: "GJ-1"}, []int64{7, 3}},
		"epic":   {Filter{Epic: "GJ-E1"}, []int64{8, 2}},
	} {
		f.exec(`DELETE FROM activity WHERE id > 8`)
		var got []int64
		page := ticket.Page{Limit: 1}
		for range len(c.want) + 1 {
			ids, next := f.list(alice, c.filter, page)
			got = append(got, ids...)
			f.exec(`INSERT INTO activity (board_id, ticket_id, epic_id, at, interface, action) VALUES (1, 21, NULL, 1, 'system', 'new'), (1, NULL, 31, 1, 'system', 'new')`)
			if next == "" {
				break
			}
			page.Cursor = next
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: paged %v, want %v", name, got, c.want)
		}
	}
}

func TestPageLimits(t *testing.T) {
	f := newFixture(t)
	for range ticket.MaxPageLimit + 1 {
		f.exec(`INSERT INTO activity (board_id, at, interface, action) VALUES (1, 1, 'system', 'new')`)
	}
	for limit, want := range map[int]int{0: ticket.DefaultPageLimit, ticket.MaxPageLimit: ticket.MaxPageLimit} {
		if ids, next := f.list(alice, Filter{}, ticket.Page{Limit: limit}); len(ids) != want || next == "" {
			t.Errorf("limit %d: %d entries, next %q, want %d and a cursor", limit, len(ids), next, want)
		}
	}
}

func TestClearedOutEntriesAreLeftOut(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (1, 1, 1, 1, 1, 1)`)
	f.exec(`INSERT INTO activity (id, board_id, ticket_id, epic_id, at, interface, action) VALUES (9, 1, 22, 31, 1, 'system', 'ticket.edit')`)
	f.exec(`UPDATE ticket SET clearout_id = 1 WHERE id = 21`)
	f.exec(`UPDATE epic SET clearout_id = 1 WHERE id = 31`)
	if got, _ := f.list(alice, Filter{}, ticket.Page{}); !slices.Equal(got, []int64{4, 1}) {
		t.Errorf("entries = %v, want 4 and 1", got)
	}
	if got, _ := f.list(alice, Filter{Ticket: "GJ-2"}, ticket.Page{}); !slices.Equal(got, []int64{4}) {
		t.Errorf("entries of GJ-2 = %v, want 4 without the one about the cleared-out epic", got)
	}
	f.refused(alice, "GJ", Filter{Ticket: "GJ-1"}, ticket.Page{}, contract.NotFound, FieldTicket)
	f.refused(alice, "GJ", Filter{Epic: "GJ-E1"}, ticket.Page{}, contract.NotFound, FieldEpic)
}

func (f *fixture) refused(p auth.Principal, board string, filter Filter, page ticket.Page, want contract.Code, field string) {
	f.t.Helper()
	_, err := f.svc.List(context.Background(), p, board, filter, page)
	if d, _ := errs.DetailsOf(err); contract.CodeOf(err) != want || d.Field != field {
		f.t.Errorf("%s on %s, %+v %+v: %v, want %s for %q", p.Name, board, filter, page, err, want, field)
	}
}

func TestRefusals(t *testing.T) {
	f := newFixture(t)
	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	f.refused(auth.Principal{}, "GJ", Filter{}, ticket.Page{}, contract.IdentityNotResolved, "")
	for _, filter := range []Filter{{}, {Ticket: "GJ-1"}, {Epic: "GJ-E1"}} {
		f.refused(bob, "GJ", filter, ticket.Page{}, contract.NotFound, "board")
	}
	f.refused(alice, "NONE", Filter{}, ticket.Page{}, contract.NotFound, "board")
	f.refused(alice, "GJ", Filter{Ticket: "GJ-99"}, ticket.Page{}, contract.NotFound, FieldTicket)
	f.refused(alice, "GJ", Filter{Epic: "GJ-E99"}, ticket.Page{}, contract.NotFound, FieldEpic)
	f.refused(alice, "GJ", Filter{Ticket: "GJ-1", Epic: "GJ-E1"}, ticket.Page{}, contract.InvalidInput, FieldTicket)
	f.refused(alice, "GJ", Filter{Ticket: "OPS-1"}, ticket.Page{}, contract.InvalidInput, FieldTicket)
	f.refused(alice, "GJ", Filter{Epic: "OPS-E1"}, ticket.Page{}, contract.InvalidInput, FieldEpic)
	f.refused(alice, "GJ", Filter{Ticket: "GJ-E1"}, ticket.Page{}, contract.InvalidInput, FieldTicket)
	f.refused(alice, "GJ", Filter{Epic: "GJ-1"}, ticket.Page{}, contract.InvalidInput, FieldEpic)
	for _, limit := range []int{-1, ticket.MaxPageLimit + 1} {
		f.refused(alice, "GJ", Filter{}, ticket.Page{Limit: limit}, contract.InvalidInput, ticket.FieldLimit)
	}
	for _, cursor := range []string{"!", encode("x"), encode("0"), encode("+7"), encode(strings.Repeat("9", 30))} {
		f.refused(alice, "GJ", Filter{}, ticket.Page{Cursor: cursor}, contract.InvalidInput, ticket.FieldCursor)
	}
}
