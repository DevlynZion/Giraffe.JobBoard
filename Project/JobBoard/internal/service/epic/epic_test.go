package epic

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var ctx = context.Background()

type fixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	tickets *ticket.Service
	claims  *claim.Service
	stepUps *stepup.Service
	now     time.Time
	board   int64
	alice   auth.Principal
	robot   auth.Principal
	other   auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(ctx, storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.alice = f.principal("alice", auth.KindHuman)
	f.robot = f.principal("robot", auth.KindAgent)
	f.other = f.principal("stranger", auth.KindHuman)
	f.board = f.addBoard("GJ")
	pipeline := write.New(st, func() time.Time {
		f.now = f.now.Add(time.Millisecond)
		return f.now
	})
	f.stepUps = stepup.New(st)
	f.stepUps.Now = func() time.Time { return f.now }
	f.tickets = ticket.New(st, pipeline, func() int64 { return 5000 })
	f.claims = claim.New(st, pipeline, f.tickets, func() int64 { return 5000 })
	f.svc = New(st, pipeline, f.tickets, f.stepUps)
	return f
}

func (f *fixture) exec(query string, args ...any) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(query, args...)
	if err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) text(query string, args ...any) string {
	f.t.Helper()
	var s string
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&s); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return s
}

func (f *fixture) principal(name string, kind auth.Kind) auth.Principal {
	id := f.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, 1)`, name, name, string(kind))
	return auth.Principal{AccountID: id, Kind: kind, Name: name, Scope: auth.ScopeFull}
}

func (f *fixture) addBoard(key string) int64 {
	board := f.exec(`INSERT INTO board (key, name, default_branch, created_at, updated_at) VALUES (?, ?, 'main', 1, 1)`, key, key)
	for _, p := range []auth.Principal{f.alice, f.robot} {
		f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?, ?, 1)`, board, p.AccountID)
	}
	return board
}

func actor(p auth.Principal) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}}
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func (f *fixture) epic(title string) Epic {
	f.t.Helper()
	return must[Epic](f.t)(f.svc.Create(ctx, actor(f.alice), "GJ", Fields{Title: title}))
}

func (f *fixture) ticketIn(e Epic) ticket.Ticket {
	f.t.Helper()
	return must[ticket.Ticket](f.t)(f.tickets.Create(ctx, actor(f.alice), "GJ", ticket.Fields{Title: "T", Epic: e.Ref}))
}

func (f *fixture) move(tk ticket.Ticket, to ticket.Column) {
	f.t.Helper()
	must[ticket.Ticket](f.t)(f.tickets.Move(ctx, actor(f.alice), tk.Ref, string(to), nil))
}

func (f *fixture) closeTicket(tk ticket.Ticket) {
	f.t.Helper()
	must[ticket.Ticket](f.t)(f.tickets.Close(ctx, actor(f.alice), tk.Ref, ticket.Closing{}))
}

func (f *fixture) claim(tk ticket.Ticket, p auth.Principal) {
	f.t.Helper()
	must[claim.Claimed](f.t)(f.claims.Claim(ctx, actor(p), tk.Ref, claim.Options{}))
}

func (f *fixture) show(id string) Epic {
	f.t.Helper()
	return must[Epic](f.t)(f.svc.Show(ctx, f.alice.AccountID, id))
}

func (f *fixture) unchanged(what string, fn func()) {
	f.t.Helper()
	const query = `SELECT (SELECT COUNT(*) FROM activity) || '/' || (SELECT COUNT(*) FROM board_event)`
	before := f.text(query)
	fn()
	if after := f.text(query); after != before {
		f.t.Errorf("%s wrote history or events: %s, was %s", what, after, before)
	}
}

func wantError(t *testing.T, err error, code contract.Code, field string) errs.Details {
	t.Helper()
	d, _ := errs.DetailsOf(err)
	if contract.CodeOf(err) != code || d.Field != field {
		t.Fatalf("error = %v (code %q, field %q), want %q on %q", err, contract.CodeOf(err), d.Field, code, field)
	}
	return d
}

func TestEpicsAreNumberedApartFromTickets(t *testing.T) {
	f := newFixture(t)
	first := f.epic("One")
	tk := f.ticketIn(first)
	second := f.epic("Two")
	if first.Ref != "GJ-E1" || second.Ref != "GJ-E2" || tk.Ref != "GJ-1" {
		t.Errorf("refs = %s, %s, %s", first.Ref, second.Ref, tk.Ref)
	}
	marks := must[[]store.CounterHighWater](t)(func() (marks []store.CounterHighWater, err error) {
		err = f.st.SecurityRead(ctx, func(sec *store.Security) error {
			marks, err = sec.HighWaters(ctx)
			return err
		})
		return marks, err
	}())
	if len(marks) != 2 || marks[0].Kind != store.CounterEpic || marks[0].HighWater != 100 {
		t.Errorf("marks = %+v", marks)
	}
	must[Epic](t)(f.svc.Delete(ctx, actor(f.robot), "gj-e2"))
	if e := f.epic("Three"); e.Ref != "GJ-E3" {
		t.Errorf("after deleting GJ-E2 the next epic is %s", e.Ref)
	}
	f.exec(`UPDATE board SET next_epic_number = 101`)
	if e := f.epic("Later"); e.Ref != "GJ-E101" {
		t.Errorf("epic past the mark = %s", e.Ref)
	}
}

func TestCreateEpic(t *testing.T) {
	f := newFixture(t)
	e := must[Epic](t)(f.svc.Create(ctx, actor(f.robot), "gj", Fields{Title: " Login ", Description: "Use **passkeys**.", Colour: "Teal"}))
	if e.Title != "Login" || e.Description != "Use **passkeys**." || e.Colour != "teal" || e.State != Open || e.Revision != 1 || e.CreatedBy != "robot" || e.BoardKey != "GJ" {
		t.Errorf("epic = %+v", e)
	}
	if got := f.text(`SELECT action || epic_id || COALESCE(ticket_id, '-') FROM activity`); got != "epic.create1-" {
		t.Errorf("activity = %s", got)
	}
	if got := f.text(`SELECT entity || entity_id || json_extract(change, '$.id') FROM board_event`); got != "epic1GJ-E1" {
		t.Errorf("event = %s", got)
	}
}

func TestColoursGoRoundThePalette(t *testing.T) {
	f := newFixture(t)
	seen := map[string]bool{}
	for i := range 13 {
		e := f.epic("E")
		if want := Palette[i%12]; e.Colour != want {
			t.Errorf("%s is %s, want %s", e.Ref, e.Colour, want)
		}
		seen[e.Colour] = true
	}
	if len(seen) != 12 {
		t.Errorf("%d different colours, want 12", len(seen))
	}
}

func TestCreateEpicRefusals(t *testing.T) {
	f := newFixture(t)
	secret := "-----BEGIN RSA " + "PRIVATE KEY-----\nabc"
	for _, c := range []struct {
		name   string
		by     auth.Principal
		board  string
		fields Fields
		code   contract.Code
		field  string
	}{
		{"no title", f.alice, "GJ", Fields{Title: " "}, contract.InvalidInput, "title"},
		{"two lines", f.alice, "GJ", Fields{Title: "a\nb"}, contract.InvalidInput, "title"},
		{"long title", f.alice, "GJ", Fields{Title: strings.Repeat("x", 201)}, contract.TooLarge, "title"},
		{"long description", f.alice, "GJ", Fields{Title: "a", Description: strings.Repeat("x", 65537)}, contract.TooLarge, "description"},
		{"colour", f.alice, "GJ", Fields{Title: "a", Colour: "#ff0000"}, contract.InvalidInput, "colour"},
		{"secret", f.alice, "GJ", Fields{Title: "a", Description: secret}, contract.PossibleSecret, "description"},
		{"no board", f.alice, "ZZ", Fields{Title: "a"}, contract.NotFound, "board"},
		{"not a member", f.other, "GJ", Fields{Title: "a"}, contract.NotFound, "board"},
		{"no account", auth.Principal{}, "GJ", Fields{Title: "a"}, contract.IdentityNotResolved, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.svc.Create(ctx, actor(c.by), c.board, c.fields)
			wantError(t, err, c.code, c.field)
		})
	}
	must[Epic](t)(f.svc.Create(ctx, actor(f.alice), "GJ", Fields{Title: "a", Description: secret, ConfirmPossibleSecret: true}))
}

func TestShowEpicRefusals(t *testing.T) {
	f := newFixture(t)
	f.epic("One")
	for id, code := range map[string]contract.Code{"GJ-1": contract.InvalidInput, "GJ-E0": contract.InvalidInput, "GJ-E": contract.InvalidInput, "GJ-E1x": contract.InvalidInput, "GJ-E2": contract.NotFound} {
		_, err := f.svc.Show(ctx, f.alice.AccountID, id)
		wantError(t, err, code, FieldEpic)
	}
	_, err := f.svc.Show(ctx, f.other.AccountID, "GJ-E1")
	wantError(t, err, contract.NotFound, FieldEpic)
}

func TestEditEpic(t *testing.T) {
	f := newFixture(t)
	f.epic("Login")
	title, description, colour, empty := "Login revamp", "Goal", "RED", ""
	edit := func(p Patch, revision int64) (Epic, error) {
		return f.svc.Edit(ctx, actor(f.robot), "GJ-E1", p, revision)
	}
	e := must[Epic](t)(edit(Patch{Title: &title, Description: &description}, 1))
	if e.Title != title || e.Description != description || e.Revision != 2 || e.UpdatedBy != "robot" {
		t.Errorf("edited = %+v", e)
	}
	if d := wantError(t, second(edit(Patch{Title: &empty}, 2)), contract.InvalidInput, "title"); d.Reason == "" {
		t.Error("no reason")
	}
	if d := wantError(t, second(edit(Patch{Description: &empty}, 1)), contract.Conflict, "revision"); d.Revision != 2 {
		t.Errorf("conflict names revision %d, want 2", d.Revision)
	}
	wantError(t, second(edit(Patch{Title: &title}, 0)), contract.Conflict, "revision")
	wantError(t, second(edit(Patch{}, 2)), contract.InvalidInput, "")
	if e = must[Epic](t)(edit(Patch{Colour: &colour}, 0)); e.Colour != "red" || e.Revision != 3 {
		t.Errorf("recoloured = %+v", e)
	}
	f.unchanged("an edit that changes nothing", func() {
		if e = must[Epic](t)(edit(Patch{Title: &title, Description: &description, Colour: &colour}, 3)); e.Revision != 3 {
			t.Errorf("revision = %d, want 3", e.Revision)
		}
	})
	if e = must[Epic](t)(edit(Patch{Description: &empty}, 3)); e.Description != "" {
		t.Errorf("description = %q", e.Description)
	}
	if got := f.text(`SELECT group_concat(field) FROM activity WHERE action = 'epic.edit' AND epic_id = 1`); got != "title,description,colour,description" {
		t.Errorf("history = %s", got)
	}
}

func second[T any](_ T, err error) error {
	return err
}

func TestTicketMembership(t *testing.T) {
	f := newFixture(t)
	one, two := f.epic("One"), f.epic("Two")
	tk := must[ticket.Ticket](t)(f.tickets.Create(ctx, actor(f.robot), "GJ", ticket.Fields{Title: "T"}))
	set := func(epic string) ticket.Ticket {
		t.Helper()
		return must[ticket.Ticket](t)(f.svc.SetTicketEpic(ctx, actor(f.robot), tk.Ref, epic))
	}
	if got := set("gj-e1"); got.Epic == nil || got.Epic.Ref != one.Ref || got.Revision != 2 {
		t.Errorf("added = %+v", got)
	}
	f.unchanged("naming the same epic", func() { set(one.Ref) })
	if got := set(two.Ref); got.Epic == nil || got.Epic.Ref != two.Ref {
		t.Errorf("moved = %+v", got)
	}
	if one, two = f.show(one.Ref), f.show(two.Ref); one.Progress.Total != 0 || two.Progress.Total != 1 || two.Revision != 1 {
		t.Errorf("after the move: %+v, %+v", one, two)
	}
	if got := set(""); got.Epic != nil {
		t.Errorf("removed = %+v", got)
	}
	f.unchanged("removing it again", func() { set("") })
	if got := f.text(`SELECT group_concat(epic_id || COALESCE(old_value, '-') || COALESCE(new_value, '-') || message, ';') FROM activity WHERE field = 'epic' ORDER BY id`); got != `1-"GJ-E1"Added GJ-1 to GJ-E1;2"GJ-E1""GJ-E2"Moved GJ-1 from GJ-E1 to GJ-E2;2"GJ-E2"-Removed GJ-1 from GJ-E2` {
		t.Errorf("history = %s", got)
	}
	if got := f.text(`SELECT group_concat(json_extract(change, '$.epic_id') || COALESCE(json_extract(change, '$.epic'), '-')) FROM board_event WHERE entity = 'ticket' ORDER BY seq`); got != "1GJ-E1,1GJ-E2,2GJ-E2,2-" {
		t.Errorf("events = %s, want one for every epic the ticket joined or left", got)
	}
}

func TestTicketMembershipRefusals(t *testing.T) {
	f := newFixture(t)
	f.addBoard("ZZ")
	must[Epic](t)(f.svc.Create(ctx, actor(f.alice), "ZZ", Fields{Title: "Elsewhere"}))
	f.epic("Open")
	f.epic("Closed")
	must[Epic](t)(f.svc.Close(ctx, actor(f.robot), "GJ-E2", false))
	tk := must[ticket.Ticket](t)(f.tickets.Create(ctx, actor(f.alice), "GJ", ticket.Fields{Title: "T"}))
	for epic, code := range map[string]contract.Code{"ZZ-E1": contract.InvalidInput, "GJ-E9": contract.InvalidInput, "GJ-1": contract.InvalidInput, "GJ-E2": contract.Conflict} {
		_, err := f.svc.SetTicketEpic(ctx, actor(f.alice), tk.Ref, epic)
		wantError(t, err, code, FieldEpic)
		_, err = f.tickets.Create(ctx, actor(f.alice), "GJ", ticket.Fields{Title: "T", Epic: epic})
		wantError(t, err, code, FieldEpic)
	}
	f.claim(tk, f.alice)
	_, err := f.svc.SetTicketEpic(ctx, actor(f.robot), tk.Ref, "GJ-E1")
	if d := wantError(t, err, contract.Forbidden, ""); d.Holder != "alice" {
		t.Errorf("holder = %q", d.Holder)
	}
	if got := must[ticket.Ticket](t)(f.svc.SetTicketEpic(ctx, actor(f.alice), tk.Ref, "GJ-E1")); got.Epic == nil || got.Claim == nil {
		t.Errorf("changed by the holder = %+v", got)
	}
}

func TestCreateTicketInAnEpic(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	tk := f.ticketIn(e)
	if tk.Epic == nil || tk.Epic.Ref != e.Ref {
		t.Errorf("ticket = %+v", tk)
	}
	if got := f.text(`SELECT epic_id || json_extract(new_value, '$.epic') FROM activity WHERE action = 'ticket.create'`); got != "1GJ-E1" {
		t.Errorf("history = %s", got)
	}
	f.move(tk, ticket.Ready)
	if got := f.text(`SELECT group_concat(json_extract(change, '$.epic_id')) FROM board_event WHERE entity = 'ticket'`); got != "1,1" {
		t.Errorf("epic_id of the ticket's events = %s, want 1,1", got)
	}
}

func TestProgressIsCountedLive(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	if _, ok := e.Progress.Percent(); ok || e.Progress != (Progress{}) {
		t.Errorf("empty epic = %+v", e.Progress)
	}
	var tk []ticket.Ticket
	for range 6 {
		tk = append(tk, f.ticketIn(e))
	}
	f.move(tk[1], ticket.Ready)
	f.move(tk[2], ticket.Review)
	f.move(tk[3], ticket.Done)
	for _, closed := range tk[4:] {
		f.exec(`UPDATE ticket SET attention = 1, unfinished_blockers = 1 WHERE id = ?`, closed.ID)
		f.closeTicket(closed)
	}
	f.exec(`UPDATE ticket SET stage = 'in_progress', attention = 1 WHERE id = ?`, tk[2].ID)
	must[ticket.Ticket](t)(f.tickets.AddDependency(ctx, actor(f.alice), tk[1].Ref, tk[0].Ref))
	f.ticketIn(f.epic("Other"))
	p := f.show(e.Ref).Progress
	if want := (Progress{Backlog: 1, Ready: 1, InProgress: 1, Done: 1, Closed: 2, Total: 6, Blocked: 1, Flagged: 1}); p != want {
		t.Errorf("progress = %+v, want %+v", p, want)
	}
	if percent, ok := p.Percent(); percent != 50 || !ok {
		t.Errorf("percent = %d", percent)
	}
}

func TestPercentIsRoundedDown(t *testing.T) {
	for _, c := range []struct{ done, closed, total, want int64 }{{7, 0, 12, 58}, {199, 0, 200, 99}, {1, 1, 2, 100}, {0, 0, 3, 0}} {
		if got, ok := (Progress{Done: c.done, Closed: c.closed, Total: c.total}).Percent(); got != c.want || !ok {
			t.Errorf("%+v = %d", c, got)
		}
	}
}

func TestAnyoneClosesAnEpicWhoseTicketsAreClosed(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	tk := f.ticketIn(e)
	f.move(tk, ticket.Done)
	_, err := f.svc.Close(ctx, actor(f.robot), e.Ref, true)
	wantError(t, err, contract.Forbidden, "")
	f.closeTicket(tk)
	closed := must[Epic](t)(f.svc.Close(ctx, actor(f.robot), e.Ref, false))
	if closed.State != Closed || closed.ClosedBy != "robot" || closed.ClosedAt.IsZero() || closed.Revision != 2 {
		t.Errorf("closed = %+v", closed)
	}
	_, err = f.svc.Close(ctx, actor(f.robot), e.Ref, false)
	wantError(t, err, contract.Conflict, FieldEpic)

	reopened := must[Epic](t)(f.svc.Reopen(ctx, actor(f.robot), e.Ref))
	if reopened.State != Open || reopened.Progress.Closed != 1 || !reopened.ClosedAt.Equal(closed.ClosedAt) {
		t.Errorf("reopened = %+v", reopened)
	}
	_, err = f.svc.Reopen(ctx, actor(f.alice), e.Ref)
	wantError(t, err, contract.Conflict, FieldEpic)
	if got := f.text(`SELECT group_concat(action) FROM activity WHERE field = 'state'`); got != "epic.close,epic.reopen" {
		t.Errorf("history = %s", got)
	}
}

func TestAHumanClosesAnEpicEarlyAfterAWarning(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	var tk []ticket.Ticket
	for range 12 {
		tk = append(tk, f.ticketIn(e))
	}
	for _, done := range tk[:8] {
		f.move(done, ticket.Done)
	}
	dependant := must[ticket.Ticket](t)(f.tickets.Create(ctx, actor(f.alice), "GJ", ticket.Fields{Title: "Waits"}))
	must[ticket.Ticket](t)(f.tickets.AddDependency(ctx, actor(f.alice), dependant.Ref, tk[11].Ref))
	_, err := f.svc.Close(ctx, actor(f.alice), e.Ref, false)
	if d := wantError(t, err, contract.Conflict, FieldConfirmOpenTickets); d.Reason != "4 of 12 tickets are not done. Close anyway?" {
		t.Errorf("warning = %q", d.Reason)
	}
	closed := must[Epic](t)(f.svc.Close(ctx, actor(f.alice), e.Ref, true))
	if closed.State != Closed || closed.Progress.Closed != 12 {
		t.Errorf("closed = %+v", closed)
	}
	last := must[ticket.Ticket](t)(f.tickets.Show(ctx, f.alice.AccountID, tk[11].Ref))
	if !last.Closed || last.ClosedBy != "alice" || last.CloseReason != "closed with epic GJ-E1" {
		t.Errorf("last ticket = %+v", last)
	}
	if waits := must[ticket.Ticket](t)(f.tickets.Show(ctx, f.alice.AccountID, dependant.Ref)); waits.Blocked() {
		t.Error("the closed ticket still blocks")
	}
}

func TestTheWarningNamesTicketsThatAreDoneButNotClosed(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	f.closeTicket(f.ticketIn(e))
	f.move(f.ticketIn(e), ticket.Done)
	_, err := f.svc.Close(ctx, actor(f.alice), e.Ref, false)
	if d := wantError(t, err, contract.Conflict, FieldConfirmOpenTickets); d.Reason != "1 of 2 tickets is done but not closed. Close anyway?" {
		t.Errorf("warning = %q", d.Reason)
	}
}

func TestAnEpicWithClaimedOrReviewTicketsStaysOpen(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	claimed, review, free := f.ticketIn(e), f.ticketIn(e), f.ticketIn(e)
	f.move(claimed, ticket.Ready)
	f.claim(claimed, f.robot)
	f.move(review, ticket.Review)
	_, err := f.svc.Close(ctx, actor(f.alice), e.Ref, true)
	if d := wantError(t, err, contract.Conflict, FieldEpic); !strings.HasSuffix(d.Reason, ": GJ-1, GJ-2") {
		t.Errorf("reason = %q", d.Reason)
	}
	if e = f.show(e.Ref); e.State != Open || e.Progress.Closed != 0 {
		t.Errorf("after the refusal: %+v", e)
	}
	must[ticket.Ticket](t)(f.claims.Release(ctx, actor(f.robot), claimed.Ref, ""))
	f.closeTicket(review)
	if e = must[Epic](t)(f.svc.Close(ctx, actor(f.alice), e.Ref, true)); e.Progress.Closed != 3 {
		t.Errorf("closed with %s = %+v", free.Ref, e.Progress)
	}
	if got := f.text(`SELECT group_concat(COALESCE(json_extract(change, '$.epic_id'), '-')) FROM board_event WHERE entity IN ('ticket', 'claim')`); strings.Contains(got, "-") {
		t.Errorf("epic_id of the events = %s", got)
	}
}

func TestDeleteOnlyWithoutTickets(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	tk := f.ticketIn(e)
	f.closeTicket(tk)
	_, err := f.svc.Delete(ctx, actor(f.alice), e.Ref)
	wantError(t, err, contract.Conflict, FieldEpic)
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (1, ?, 1, 0, 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET clearout_id = 1`)
	_, err = f.svc.Delete(ctx, actor(f.alice), e.Ref)
	if d := wantError(t, err, contract.Conflict, FieldEpic); !strings.Contains(d.Reason, "cleared-out") {
		t.Errorf("reason = %q", d.Reason)
	}
	f.exec(`UPDATE ticket SET clearout_id = NULL`)
	must[ticket.Ticket](t)(f.svc.SetTicketEpic(ctx, actor(f.alice), tk.Ref, ""))
	if gone := must[Epic](t)(f.svc.Delete(ctx, actor(f.alice), e.Ref)); gone.Ref != e.Ref {
		t.Errorf("deleted = %+v", gone)
	}
	_, err = f.svc.Show(ctx, f.alice.AccountID, e.Ref)
	wantError(t, err, contract.NotFound, FieldEpic)
	if got := f.text(`SELECT message FROM activity WHERE action = 'epic.delete'`); got != `Deleted epic GJ-E1 "One"` {
		t.Errorf("history = %s", got)
	}
}

func TestListShowsOpenEpicsFirstThenTheLatestUpdated(t *testing.T) {
	f := newFixture(t)
	for range 5 {
		f.epic("E")
	}
	must[Epic](t)(f.svc.Close(ctx, actor(f.alice), "GJ-E5", false))
	must[Epic](t)(f.svc.Close(ctx, actor(f.alice), "GJ-E4", false))
	f.ticketIn(f.show("GJ-E1"))
	want := []string{"GJ-E1", "GJ-E3", "GJ-E2", "GJ-E4", "GJ-E5"}
	for _, limit := range []int{0, 1, 2, 3} {
		var got []string
		page := ticket.Page{Limit: limit}
		for {
			list := must[ListPage](t)(f.svc.List(ctx, f.robot.AccountID, "gj", page))
			for _, e := range list.Epics {
				got = append(got, e.Ref)
				if e.Ref == "GJ-E1" && e.Progress.Backlog != 1 {
					t.Errorf("progress of GJ-E1 = %+v", e.Progress)
				}
			}
			if page.Cursor = list.NextCursor; page.Cursor == "" {
				break
			}
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("pages of %d = %v, want %v", limit, got, want)
		}
	}
	for _, cursor := range []string{"!", base64.RawURLEncoding.EncodeToString([]byte("1.2")), base64.RawURLEncoding.EncodeToString([]byte("0.1.2x"))} {
		_, err := f.svc.List(ctx, f.alice.AccountID, "GJ", ticket.Page{Cursor: cursor})
		wantError(t, err, contract.InvalidInput, ticket.FieldCursor)
	}
	_, err := f.svc.List(ctx, f.other.AccountID, "GJ", ticket.Page{})
	wantError(t, err, contract.NotFound, "board")
}
