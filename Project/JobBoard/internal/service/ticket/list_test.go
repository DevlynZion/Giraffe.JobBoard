package ticket

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func (f *fixture) list(filter Filter, page Page) ListPage {
	f.t.Helper()
	got, err := f.svc.List(context.Background(), f.robot.AccountID, " gj ", filter, page)
	if err != nil {
		f.t.Fatalf("List(%+v, %+v): %v", filter, page, err)
	}
	return got
}

func listed(p ListPage) []int64 {
	out := make([]int64, len(p.Tickets))
	for i, t := range p.Tickets {
		out[i] = t.Number
	}
	return out
}

func (f *fixture) wantList(filter Filter, want ...int64) {
	f.t.Helper()
	if got := listed(f.list(filter, Page{})); !slices.Equal(got, want) {
		f.t.Errorf("List(%+v) = %v, want %v", filter, got, want)
	}
}

func (f *fixture) allPages(filter Filter, limit int) []int64 {
	f.t.Helper()
	var out []int64
	page := Page{Limit: limit}
	for {
		got := f.list(filter, page)
		if len(got.Tickets) > limit {
			f.t.Fatalf("page of %d tickets, limit %d", len(got.Tickets), limit)
		}
		out = append(out, listed(got)...)
		if got.NextCursor == "" {
			return out
		}
		page.Cursor = got.NextCursor
	}
}

func (f *fixture) oneInEachColumn() {
	f.t.Helper()
	for _, column := range []Column{Done, Review, InProgress, Ready, Backlog, Ready} {
		f.createIn(column, string(column))
	}
	tk := f.mustCreate(f.alice, Fields{Title: "Closed"})
	f.mustClose(f.alice, tk, "")
}

func TestListShowsOpenColumnsUnlessAsked(t *testing.T) {
	f := newFixture(t)
	if got := f.list(Filter{}, Page{}); got.Tickets == nil || len(got.Tickets) != 0 || got.NextCursor != "" {
		t.Fatalf("empty list = %+v", got)
	}
	f.oneInEachColumn()
	otherBoard := f.addBoard("ZZ", "main")
	f.exec(`INSERT INTO ticket (board_id, number, title, "rank", created_at, updated_at) VALUES (?, 99, 'Elsewhere', 'a0', 1, 1)`, otherBoard)
	f.wantList(Filter{}, 5, 4, 6, 3, 2)
	f.wantList(Filter{Columns: []string{""}}, 5, 4, 6, 3, 2)
	f.wantList(Filter{Columns: []string{" ", "done"}}, 1)
	f.wantList(Filter{Columns: []string{"closed"}}, 7)
	f.wantList(Filter{Columns: []string{"closed", " Done ", "review", "review", "backlog"}}, 5, 2, 1, 7)
	got := f.list(Filter{Columns: []string{"closed"}}, Page{}).Tickets[0]
	if !got.Closed || got.Column != Backlog {
		t.Errorf("closed row = %+v", got)
	}
}

func TestListOpenByNumber(t *testing.T) {
	f := newFixture(t)
	f.oneInEachColumn()
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (1, ?, 1, 0, 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET clearout_id = 1 WHERE number = 2`)
	otherBoard := f.addBoard("ZZ", "main")
	f.exec(`INSERT INTO ticket (board_id, number, title, "rank", created_at, updated_at) VALUES (?, 99, 'Elsewhere', 'a0', 1, 1)`, otherBoard)
	ask := func(p auth.Principal, numbers ...int64) ([]int64, error) {
		got, err := f.svc.ListOpen(context.Background(), p.AccountID, " gj ", Filter{}, numbers)
		return listed(ListPage{Tickets: got}), err
	}
	got, err := ask(f.robot, 7, 5, 2, 1, 99, 1000)
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []int64{1, 5}) {
		t.Errorf("ListOpen = %v, %v, want [1 5]", got, err)
	}
	if got, err := ask(f.robot); err != nil || len(got) != 0 {
		t.Errorf("no numbers = %v, %v", got, err)
	}
	if _, err := ask(auth.Principal{}, 1); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Errorf("nobody: %v", err)
	}
	f.exec(`DELETE FROM board_member WHERE account_id = ?`, f.robot.AccountID)
	if _, err := ask(f.robot, 1); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("not a member: %v", err)
	}
	if _, err := ask(f.alice, make([]int64, MaxPageLimit+1)...); contract.CodeOf(err) != contract.InvalidInput {
		t.Errorf("too many: %v", err)
	}
}

func TestListLeavesOutClearedTickets(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B", "C")
	f.mustClose(f.alice, tks[2], "")
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (1, ?, 1, 0, 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET clearout_id = 1 WHERE number IN (1, 3)`)
	f.wantList(Filter{Columns: []string{"backlog", "closed"}}, 2)
}

func TestListOrder(t *testing.T) {
	f := newFixture(t)
	for i, priority := range []string{"low", "medium", "urgent", "medium", "high"} {
		f.mustCreate(f.alice, Fields{Title: fmt.Sprint(i), Priority: priority})
	}
	f.mustMove(f.alice, Ticket{Ref: "GJ-4"}, Backlog, &Position{Top: true})
	f.wantList(Filter{}, 3, 5, 4, 2, 1)
	f.exec(`UPDATE ticket SET "rank" = 'a0', priority = 2, created_at = CASE number WHEN 5 THEN 1 ELSE 2 END`)
	f.wantList(Filter{}, 5, 1, 2, 3, 4)
}

func TestListRow(t *testing.T) {
	f := newFixture(t)
	f.catalogue()
	tk := f.mustCreate(f.alice, Fields{Title: "Full", Priority: "high"})
	f.mustCreate(f.alice, Fields{Title: "Bare"})
	for _, label := range []string{"ui", "API"} {
		if _, err := f.svc.AddLabel(context.Background(), f.actor(f.alice), tk.Ref, LabelName{Name: label}); err != nil {
			t.Fatal(err)
		}
	}
	f.claim(tk, f.robot, "claim")
	f.exec(`INSERT INTO epic (id, board_id, number, title, colour, created_at, updated_at) VALUES (8, ?, 3, 'Login', 'teal', 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET epic_id = 8, ai_product_id = 1, ai_model_id = 1, assignee_id = ?, unfinished_blockers = 2, attention = 1 WHERE id = ?`, f.alice.AccountID, tk.ID)
	rows := f.list(Filter{}, Page{}).Tickets
	full := rows[0]
	if full.Ref != "GJ-1" || full.Title != "Full" || full.Column != Backlog || full.Closed || full.Priority != High || full.Epic != "GJ-E3" || !full.Blocked || !full.Attention || full.AIAgent != "claude" || full.AIModel != "claude-opus-5-5" {
		t.Errorf("row = %+v", full)
	}
	if full.EpicTitle != "Login" || full.EpicColour != "teal" {
		t.Errorf("epic = %q, %q", full.EpicTitle, full.EpicColour)
	}
	if want := (Place{Priority: 1, Rank: tk.Rank, CreatedAt: tk.CreatedAt.UnixMilli(), ID: tk.ID}); full.Place != want {
		t.Errorf("place = %+v, want %+v", full.Place, want)
	}
	if !slices.Equal(full.Labels, []string{"API", "ui"}) {
		t.Errorf("labels = %v", full.Labels)
	}
	if full.Holder == nil || *full.Holder != (Person{Name: "robot", Kind: "agent"}) || full.Assignee == nil || *full.Assignee != (Person{Name: "alice", Kind: "human"}) {
		t.Errorf("holder = %+v, assignee = %+v", full.Holder, full.Assignee)
	}
	bare := rows[1]
	if bare.Holder != nil || bare.Assignee != nil || bare.Epic != "" || bare.AIAgent != "" || bare.AIModel != "" || bare.Blocked || bare.Attention || len(bare.Labels) != 0 {
		t.Errorf("bare row = %+v", bare)
	}
}

func (f *fixture) filterable() {
	f.t.Helper()
	f.catalogue()
	tks := f.mustCreateMany("One", "Two", "Three", "Four")
	for _, tk := range tks[:2] {
		if _, err := f.svc.AddLabel(context.Background(), f.actor(f.alice), tk.Ref, LabelName{Name: "Bug"}); err != nil {
			f.t.Fatal(err)
		}
	}
	if _, err := f.svc.AddLabel(context.Background(), f.actor(f.alice), tks[0].Ref, LabelName{Name: "ui"}); err != nil {
		f.t.Fatal(err)
	}
	f.claim(tks[1], f.robot, "claim")
	f.claim(tks[2], f.robot, "review_hold")
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, ?, 3, 'Login', 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET assignee_id = ? WHERE number IN (1, 4)`, f.alice.AccountID)
	f.exec(`UPDATE ticket SET ai_product_id = 1 WHERE number IN (2, 3)`)
	f.exec(`UPDATE ticket SET epic_id = 8 WHERE number IN (3, 4)`)
	f.exec(`UPDATE ticket SET unfinished_blockers = 2 WHERE number = 2`)
	f.exec(`UPDATE ticket SET attention = 1 WHERE number = 3`)
	f.exec(`UPDATE ticket SET priority = 3 WHERE number = 4`)
}

var filterCases = []struct {
	name   string
	filter Filter
	want   []int64
}{
	{"label ignores case", Filter{Label: " bug "}, []int64{1, 2}},
	{"unknown label", Filter{Label: "nope"}, []int64{}},
	{"priority", Filter{Priority: "Low"}, []int64{4}},
	{"assignee", Filter{Assignee: "alice"}, []int64{1, 4}},
	{"assignee with no ticket", Filter{Assignee: "robot"}, []int64{}},
	{"holder", Filter{Holder: "robot"}, []int64{2, 3}},
	{"AI agent", Filter{AIAgent: "claude"}, []int64{2, 3}},
	{"retired AI agent", Filter{AIAgent: "oldbot"}, []int64{}},
	{"blocked", Filter{Blocked: ptr(true)}, []int64{2}},
	{"not blocked", Filter{Blocked: ptr(false)}, []int64{1, 3, 4}},
	{"flagged", Filter{Flagged: ptr(true)}, []int64{3}},
	{"not flagged", Filter{Flagged: ptr(false)}, []int64{1, 2, 4}},
	{"epic", Filter{Epic: "gj-e3"}, []int64{3, 4}},
	{"no open epic", Filter{NoOpenEpic: true}, []int64{1, 2}},
	{"text", Filter{Text: "two"}, []int64{2}},
	{"all must match", Filter{Label: "bug", Holder: "robot", AIAgent: "claude", Blocked: ptr(true), Text: "two"}, []int64{2}},
	{"one does not match", Filter{Label: "bug", Assignee: "alice", Blocked: ptr(true)}, []int64{}},
}

func ptr(v bool) *bool {
	return &v
}

func TestListFilters(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	for _, c := range filterCases {
		t.Run(c.name, func(t *testing.T) {
			if got := listed(f.list(c.filter, Page{})); !slices.Equal(got, c.want) {
				t.Errorf("list = %v, want %v", got, c.want)
			}
		})
	}
}

func TestTicketsOfAClosedEpicHaveNoOpenEpic(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	f.wantList(Filter{NoOpenEpic: true, Epic: "GJ-E3"})
	f.exec(`UPDATE epic SET state = 'closed', closed_at = 1`)
	f.wantList(Filter{NoOpenEpic: true, Epic: "GJ-E3"}, 3, 4)
}

func TestTicketsByNumberTakeTheSameFilters(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	ask := func(filter Filter, numbers ...int64) ([]int64, error) {
		got, err := f.svc.ListOpen(context.Background(), f.robot.AccountID, "GJ", filter, numbers)
		return listed(ListPage{Tickets: got}), err
	}
	for _, c := range filterCases {
		t.Run(c.name, func(t *testing.T) {
			if got, err := ask(c.filter, 1, 2, 3, 4); err != nil || !slices.Equal(got, c.want) {
				t.Errorf("by number = %v, %v, want %v", got, err, c.want)
			}
		})
	}
	if got, err := ask(Filter{Label: "bug"}, 2, 3); err != nil || !slices.Equal(got, []int64{2}) {
		t.Errorf("bugs among 2 and 3 = %v, %v, want 2", got, err)
	}
	if _, err := ask(Filter{Holder: "nobody"}, 1); contract.CodeOf(err) != contract.InvalidInput {
		t.Errorf("unknown holder: %v", err)
	}
}

func TestClosedTicketsTakeTheSameFilters(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	f.exec(`UPDATE ticket SET closed = 1, closed_at = 1000 - number`)
	for _, c := range filterCases {
		t.Run(c.name, func(t *testing.T) {
			archived, err := f.svc.ArchiveList(context.Background(), f.robot.AccountID, "GJ", c.filter, Page{})
			if err != nil || !slices.Equal(numbers(archived), c.want) {
				t.Errorf("archive = %v, %v, want %v", numbers(archived), err, c.want)
			}
			c.filter.Columns = []string{"closed"}
			if got := listed(f.list(c.filter, Page{})); !slices.Equal(got, c.want) {
				t.Errorf("closed list = %v, want %v", got, c.want)
			}
		})
	}
}

func TestArchiveColumnFilter(t *testing.T) {
	f := newFixture(t)
	for _, column := range []Column{Backlog, Ready, Review, Done} {
		f.mustClose(f.alice, f.createIn(column, string(column)), "")
	}
	got, err := f.svc.ArchiveList(context.Background(), f.alice.AccountID, "GJ", Filter{Columns: []string{"ready", "done"}}, Page{})
	if err != nil || !slices.Equal(numbers(got), []int64{4, 2}) {
		t.Errorf("archive = %v, %v, want [4 2]", numbers(got), err)
	}
	_, err = f.svc.ArchiveList(context.Background(), f.alice.AccountID, "GJ", Filter{Columns: []string{"closed"}}, Page{})
	wantField(t, err, contract.InvalidInput, FieldColumn)
}

func TestListSearch(t *testing.T) {
	f := newFixture(t)
	f.mustCreate(f.alice, Fields{Title: "Login page"})
	f.mustCreate(f.alice, Fields{Title: "Second", Description: "The café login fails"})
	tk := f.mustCreate(f.alice, Fields{Title: "Third"})
	comment, err := f.svc.AddComment(context.Background(), f.actor(f.alice), tk.Ref, CommentText{Body: "Seen in the zebra module, see GJ-1"})
	if err != nil {
		t.Fatal(err)
	}
	f.wantList(Filter{Text: "LOGIN"}, 1, 2)
	f.wantList(Filter{Text: "page login"}, 1)
	f.wantList(Filter{Text: "login -- cafe"}, 2)
	f.wantList(Filter{Text: "log"})
	f.wantList(Filter{Text: "zebra"}, 3)
	f.wantList(Filter{Text: "third zebra gj-1"}, 3)
	f.wantList(Filter{Text: "  "}, 1, 2, 3)
	for _, text := range []string{`"login page"`, `(login)`, `login*`, `page"`, `^login`, `title:login`, `login OR zebra`, `login NOT page`, `NEAR(login page)`, `{title}`, `'`, `a'b`} {
		if _, err := f.svc.List(context.Background(), f.alice.AccountID, "GJ", Filter{Text: text}, Page{}); err != nil && contract.CodeOf(err) != contract.InvalidInput {
			t.Errorf("search %q: %v", text, err)
		}
	}
	f.wantList(Filter{Text: `"login" (page*)`}, 1)
	f.wantList(Filter{Text: "login OR zebra"})
	f.exec(`UPDATE comment SET removed_at = 1 WHERE ticket_id = ? AND id = ?`, tk.ID, comment.ID)
	f.wantList(Filter{Text: "zebra"})
}

func TestListPagesAcrossColumns(t *testing.T) {
	f := newFixture(t)
	f.oneInEachColumn()
	filter := Filter{Columns: []string{"backlog", "ready", "in_progress", "review", "done", "closed"}}
	want := []int64{5, 4, 6, 3, 2, 1, 7}
	for limit := 1; limit <= len(want)+1; limit++ {
		if got := f.allPages(filter, limit); !slices.Equal(got, want) {
			t.Errorf("pages of %d = %v, want %v", limit, got, want)
		}
	}
	f.exec(`UPDATE ticket SET stage = 'backlog', closed = 0, closed_at = NULL, "rank" = 'a0', created_at = 5`)
	if got := f.allPages(Filter{}, 2); !slices.Equal(got, []int64{1, 2, 3, 4, 5, 6, 7}) {
		t.Errorf("pages of tied tickets = %v", got)
	}
}

func TestListPagesAreStableUnderInserts(t *testing.T) {
	f := newFixture(t)
	f.mustCreateMany("A", "B", "C", "D")
	first := f.list(Filter{}, Page{Limit: 2})
	f.mustCreate(f.alice, Fields{Title: "Before the cursor", Priority: "urgent"})
	f.mustCreate(f.alice, Fields{Title: "After the cursor", Priority: "low"})
	f.mustMove(f.alice, Ticket{Ref: "GJ-2"}, Ready, nil)
	second := f.list(Filter{Columns: []string{"backlog"}}, Page{Limit: 10, Cursor: first.NextCursor})
	if got := append(listed(first), listed(second)...); !slices.Equal(got, []int64{1, 2, 3, 4, 6}) {
		t.Errorf("pages = %v", got)
	}
}

func TestListLimits(t *testing.T) {
	f := newFixture(t)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 250)
		INSERT INTO ticket (board_id, number, title, "rank", created_at, updated_at) SELECT ?, i, 'T', 'a0', i, i FROM n`, f.board)
	want := func(limit, n int) {
		t.Helper()
		if got := f.list(Filter{}, Page{Limit: limit}); len(got.Tickets) != n || got.NextCursor == "" {
			t.Errorf("limit %d = %d tickets, cursor %q, want %d", limit, len(got.Tickets), got.NextCursor, n)
		}
	}
	want(0, 50)
	want(200, 200)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('list_default_limit', '7', 1)`)
	want(0, 7)
	want(9, 9)
	f.exec(`UPDATE instance_setting SET value = '1000'`)
	want(0, MaxPageLimit)
}

func TestListRefusals(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO epic (board_id, number, title, created_at, updated_at) VALUES (?, 3, 'Login', 1, 1)`, f.addBoard("ZZ", "main"))
	list := func(account int64, key string, filter Filter, page Page) error {
		_, err := f.svc.List(context.Background(), account, key, filter, page)
		return err
	}
	for _, c := range []struct {
		field  string
		filter Filter
	}{
		{FieldColumn, Filter{Columns: []string{"backlog", "nope"}}},
		{FieldLabel, Filter{Label: "a\nb"}},
		{FieldPriority, Filter{Priority: "asap"}},
		{FieldAssignee, Filter{Assignee: "nobody"}},
		{FieldHolder, Filter{Holder: "nobody"}},
		{FieldAIAgent, Filter{AIAgent: "nobody"}},
		{FieldEpic, Filter{Epic: "GJ-E3"}},
		{FieldEpic, Filter{Epic: "ZZ-E3"}},
		{FieldEpic, Filter{Epic: "GJ-E+3"}},
		{FieldEpic, Filter{Epic: "3"}},
		{FieldQuery, Filter{Text: `"*" --`}},
		{FieldQuery, Filter{Text: "a\x00b"}},
	} {
		wantField(t, list(f.alice.AccountID, "GJ", c.filter, Page{}), contract.InvalidInput, c.field)
	}
	wantField(t, list(f.alice.AccountID, "GJ", Filter{Text: strings.Repeat("a", 201)}, Page{}), contract.TooLarge, FieldQuery)
	for _, limit := range []int{-1, MaxPageLimit + 1} {
		wantField(t, list(f.alice.AccountID, "GJ", Filter{}, Page{Limit: limit}), contract.InvalidInput, FieldLimit)
	}
	for _, cursor := range []string{"1.2", "backlog.1.2.3", "backlog.1.2.3.", "backlog.x.2.3.a0", "backlog.-1.2.3.a0", "done.1.2.3.a0", "nope.1.2.3.a0"} {
		encoded := base64.RawURLEncoding.EncodeToString([]byte(cursor))
		wantField(t, list(f.alice.AccountID, "GJ", Filter{}, Page{Cursor: encoded}), contract.InvalidInput, FieldCursor)
	}
	wantField(t, list(f.alice.AccountID, "GJ", Filter{}, Page{Cursor: "!"}), contract.InvalidInput, FieldCursor)
	wantCode(t, list(f.other.AccountID, "GJ", Filter{}, Page{}), contract.NotFound)
	wantCode(t, list(f.alice.AccountID, "ZZ", Filter{}, Page{}), contract.NotFound)
	wantCode(t, list(0, "GJ", Filter{}, Page{}), contract.IdentityNotResolved)
}
