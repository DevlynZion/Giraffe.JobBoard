package epic

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func ptr[T any](v T) *T { return &v }

func (f *fixture) setBranch(e Epic, branch string) Epic {
	f.t.Helper()
	return must[Epic](f.t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, &branch, nil))
}

func (f *fixture) ticket(ref string) ticket.Ticket {
	f.t.Helper()
	return must[ticket.Ticket](f.t)(f.tickets.Show(ctx, f.alice.AccountID, ref))
}

func (f *fixture) join(tk ticket.Ticket, epic string) ticket.Ticket {
	f.t.Helper()
	return must[ticket.Ticket](f.t)(f.svc.SetTicketEpic(ctx, actor(f.robot), tk.Ref, epic))
}

func (f *fixture) loose() ticket.Ticket {
	f.t.Helper()
	return must[ticket.Ticket](f.t)(f.tickets.Create(ctx, actor(f.alice), "GJ", ticket.Fields{Title: "Loose"}))
}

func (f *fixture) wantBase(ref, branch, source string) {
	f.t.Helper()
	if tk := f.ticket(ref); tk.BaseBranch != branch || tk.BaseBranchSource != source {
		f.t.Errorf("%s merges into %s (%s), want %s (%s)", ref, tk.BaseBranch, tk.BaseBranchSource, branch, source)
	}
}

func (f *fixture) wantMerge(e Epic, state MergeState, waitingFor int64) {
	f.t.Helper()
	if m := f.show(e.Ref).MergeTicket; m == nil || m.State != state || m.WaitingFor != waitingFor {
		f.t.Errorf("merge ticket = %+v, want %s for %d", m, state, waitingFor)
	}
}

func (f *fixture) approve(err error) string {
	f.t.Helper()
	d, _ := errs.DetailsOf(err)
	if contract.CodeOf(err) != contract.StepUpRequired || d.StepUpID == "" {
		f.t.Fatalf("error = %v, want a step-up", err)
	}
	session := f.exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (?, randomblob(32), 1, ?, ?, ?)`,
		f.alice.AccountID, f.now.UnixMilli(), f.now.Add(time.Hour).UnixMilli(), f.now.UnixMilli())
	if err := f.stepUps.Approve(ctx, d.StepUpID, session); err != nil {
		f.t.Fatal(err)
	}
	return d.StepUpID
}

func (f *fixture) override(p auth.Principal, stepUp, id, to, reason string) (ticket.Ticket, error) {
	return f.svc.OverrideMerge(ctx, AdminActor{Actor: actor(p), StepUpID: stepUp}, id, to, reason)
}

func (f *fixture) securityEvents(event string) []store.SecurityEvent {
	f.t.Helper()
	var found []store.SecurityEvent
	err := f.st.SecurityRead(ctx, func(sec *store.Security) error {
		all, err := sec.Events(ctx)
		for _, ev := range all {
			if ev.Event == event {
				found = append(found, ev)
			}
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

func TestTicketsInheritTheEpicBranch(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	inherits, manual := f.ticketIn(e), f.ticketIn(e)
	must[ticket.Ticket](t)(f.tickets.Edit(ctx, actor(f.alice), manual.Ref, ticket.Patch{BaseBranch: ptr("release")}, 0))
	f.setBranch(e, "epic/login")
	f.wantBase(inherits.Ref, "epic/login", "epic")
	f.wantBase(manual.Ref, "release", "manual")
	later, loose, looseManual := f.ticketIn(e), f.loose(), f.loose()
	must[ticket.Ticket](t)(f.tickets.Edit(ctx, actor(f.alice), looseManual.Ref, ticket.Patch{BaseBranch: ptr("release")}, 0))
	f.wantBase(later.Ref, "epic/login", "epic")
	f.join(loose, e.Ref)
	f.join(looseManual, e.Ref)
	f.wantBase(loose.Ref, "epic/login", "epic")
	f.wantBase(looseManual.Ref, "release", "manual")
	if got := f.text(`SELECT json_extract(change, '$.base_branch.branch') FROM board_event WHERE entity_id = ? AND json_extract(change, '$.epic') = 'GJ-E1' ORDER BY seq DESC LIMIT 1`, loose.ID); got != "epic/login" {
		t.Errorf("the join event names base branch %s", got)
	}

	f.setBranch(e, "epic/sign-in")
	for _, ref := range []string{inherits.Ref, later.Ref, loose.Ref} {
		f.wantBase(ref, "epic/sign-in", "epic")
	}
	f.wantBase(manual.Ref, "release", "manual")

	other := f.epic("Plain")
	f.join(loose, other.Ref)
	f.wantBase(loose.Ref, "main", "board")
	f.join(later, "")
	f.wantBase(later.Ref, "main", "board")

	removed := must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, nil, nil))
	if removed.Branch != "" || removed.BaseBranch != "main" || removed.MergeTicket != nil {
		t.Errorf("without a branch the epic = %+v", removed.Summary)
	}
	f.wantBase(inherits.Ref, "main", "board")
	f.wantBase(manual.Ref, "release", "manual")
}

func TestSettingABranchCreatesTheMergeTicket(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	open, finished := f.ticketIn(e), f.ticketIn(e)
	f.move(finished, ticket.Done)
	set := must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), "gj-e1", ptr(" epic/login "), ptr("release")))
	if m := set.MergeTicket; set.Branch != "epic/login" || set.BaseBranch != "release" || set.Revision != 2 || m == nil || m.Ref != "GJ-3" || m.State != MergeWaiting || m.WaitingFor != 1 || set.Progress.Total != 3 {
		t.Fatalf("epic = %+v, merge ticket %+v", set.Summary, set.MergeTicket)
	}
	m := f.ticket("GJ-3")
	if m.Title != "Merge epic GJ-E1 into release" || !m.MergeTicket || m.Branch != "epic/login" || m.BaseBranch != "release" || m.Column != ticket.Ready || m.ApprovedBy != "alice" || m.Epic == nil || m.Epic.Ref != "GJ-E1" {
		t.Errorf("merge ticket = %+v", m)
	}
	if len(m.BlockedBy) != 2 || !slices.Equal(m.UnfinishedBlockerRefs(), []string{open.Ref}) || f.text(`SELECT SUM(automatic) FROM dependency`) != "2" {
		t.Errorf("blockers = %+v", m.BlockedBy)
	}
	if got := f.text(`SELECT group_concat(field || '=' || COALESCE(old_value, '-') || '>' || new_value, ' ') FROM (SELECT * FROM activity WHERE action = 'epic.edit' ORDER BY id)`); got != `branch=->"epic/login" base_branch="main">"release"` {
		t.Errorf("history = %s", got)
	}
	f.unchanged("setting the same branch", func() { f.setBranch(e, "epic/login") })

	changed := must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, ptr("epic/two"), ptr("trunk")))
	if m = f.ticket("GJ-3"); changed.MergeTicket.Ref != "GJ-3" || m.Title != "Merge epic GJ-E1 into trunk" || m.Branch != "epic/two" || m.BaseBranch != "trunk" {
		t.Errorf("changed merge ticket = %+v", m)
	}
	must[ticket.Ticket](t)(f.tickets.Edit(ctx, actor(f.alice), "GJ-3", ticket.Patch{Title: ptr("Ship it")}, m.Revision))
	must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, ptr("epic/two"), ptr("main")))
	if m = f.ticket("GJ-3"); m.Title != "Ship it" || m.BaseBranch != "main" {
		t.Errorf("a renamed merge ticket = %+v", m)
	}
}

func TestMergeTicketOfAnEmptyEpicWaitsInBacklog(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Empty")
	long := strings.Repeat("b", 250)
	must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, ptr("epic/empty"), &long))
	m := f.ticket("GJ-1")
	if m.Column != ticket.Backlog || m.ApprovedBy != "" || len([]rune(m.Title)) != 200 || !strings.HasSuffix(m.Title, "b…") {
		t.Errorf("merge ticket = %+v", m)
	}
	f.wantMerge(e, MergeReady, 0)
}

func TestMergeTicketNumberIsReserved(t *testing.T) {
	f := newFixture(t)
	e := f.epic("One")
	f.exec(`UPDATE board SET next_ticket_number = 101`)
	if m := f.setBranch(e, "epic/one").MergeTicket; m.Ref != "GJ-101" {
		t.Errorf("merge ticket = %+v", m)
	}
	err := f.st.SecurityRead(ctx, func(sec *store.Security) error {
		mark, err := sec.HighWater(ctx, "GJ", store.CounterTicket)
		if mark < 101 {
			t.Errorf("ticket high water = %d", mark)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMergeBlockersFollowTheEpic(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	first := f.ticketIn(e)
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	second, third := f.ticketIn(e), f.loose()
	f.wantMerge(e, MergeWaiting, 2)
	must[ticket.Ticket](t)(f.tickets.AddDependency(ctx, actor(f.alice), m, third.Ref))
	f.join(third, e.Ref)
	f.wantMerge(e, MergeWaiting, 3)
	_, err := f.tickets.RemoveDependency(ctx, actor(f.alice), m, third.Ref)
	wantError(t, err, contract.Forbidden, ticket.FieldBlocker)
	f.join(third, "")
	f.wantMerge(e, MergeWaiting, 2)
	if got := f.text(`SELECT group_concat(COALESCE(old_value, '-') || '>' || COALESCE(new_value, '-'), ' ') FROM (SELECT * FROM activity WHERE field = 'blocked_by' AND message LIKE '%joined%' OR message LIKE '%it left%' ORDER BY id)`); got != `->"GJ-3" ->"GJ-4" "GJ-4">-` {
		t.Errorf("history = %s", got)
	}
	f.move(first, ticket.Done)
	f.wantMerge(e, MergeWaiting, 1)
	f.closeTicket(second)
	f.wantMerge(e, MergeReady, 0)
	must[ticket.Ticket](t)(f.tickets.Reopen(ctx, actor(f.alice), second.Ref, ""))
	f.wantMerge(e, MergeWaiting, 1)
	f.closeTicket(second)
	f.claim(f.ticket(m), f.robot)
	f.wantMerge(e, MergeRunning, 0)
	must[ticket.Ticket](t)(f.claims.Release(ctx, actor(f.robot), m, "done"))
	f.wantMerge(e, MergeDone, 0)
	if p := f.show(e.Ref).Progress; p.Finished() != 3 || p.Total != 3 {
		t.Errorf("progress = %+v", p)
	}
}

func TestMergeTicketStaysInItsEpic(t *testing.T) {
	f := newFixture(t)
	e, other := f.epic("One"), f.epic("Two")
	f.ticketIn(e)
	m := f.setBranch(e, "epic/one").MergeTicket.Ref
	for _, to := range []string{other.Ref, ""} {
		_, err := f.svc.SetTicketEpic(ctx, actor(f.alice), m, to)
		wantError(t, err, contract.Conflict, FieldEpic)
	}
	f.unchanged("naming its own epic", func() { f.join(f.ticket(m), e.Ref) })
	_, err := f.tickets.Edit(ctx, actor(f.alice), m, ticket.Patch{Branch: ptr("x")}, 0)
	wantError(t, err, contract.Conflict, FieldBranch)
	_, err = f.tickets.Edit(ctx, actor(f.alice), m, ticket.Patch{BaseBranch: ptr("x")}, 0)
	wantError(t, err, contract.Conflict, FieldBaseBranch)

	after, last := f.loose(), f.loose()
	must[ticket.Ticket](t)(f.tickets.AddDependency(ctx, actor(f.alice), after.Ref, m))
	must[ticket.Ticket](t)(f.tickets.AddDependency(ctx, actor(f.alice), last.Ref, after.Ref))
	f.unchanged("a join that makes a cycle", func() {
		_, err := f.svc.SetTicketEpic(ctx, actor(f.alice), last.Ref, e.Ref)
		wantError(t, err, contract.Conflict, FieldEpic)
	})
}

func TestBlockedMergeTicketCannotFinish(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	blocker := f.ticketIn(e)
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	blocked := func(what string, err error) {
		t.Helper()
		if d := wantError(t, err, contract.Blocked, ""); !slices.Equal(d.Blockers, []int64{1}) {
			t.Errorf("%s: details = %+v", what, d)
		}
	}
	_, err := f.tickets.Move(ctx, actor(f.alice), m, "done", nil)
	blocked("move", err)
	_, err = f.tickets.Close(ctx, actor(f.alice), m, ticket.Closing{})
	blocked("close", err)

	f.move(blocker, ticket.Done)
	f.claim(f.ticket(m), f.robot)
	f.move(blocker, ticket.Backlog)
	_, err = f.claims.Release(ctx, actor(f.robot), m, "done")
	blocked("release to done", err)

	f.move(blocker, ticket.Done)
	f.closeTicket(f.ticket(m))
	f.move(blocker, ticket.Backlog)
	_, err = f.tickets.Reopen(ctx, actor(f.alice), m, "done")
	blocked("reopen into done", err)
	must[ticket.Ticket](t)(f.tickets.Reopen(ctx, actor(f.alice), m, "backlog"))
}

func TestMergeOverride(t *testing.T) {
	for _, to := range []string{"done", "closed"} {
		t.Run(to, func(t *testing.T) {
			f := newFixture(t)
			e := f.epic("Login")
			left := f.ticketIn(e)
			m := f.setBranch(e, "epic/login").MergeTicket.Ref
			_, err := f.override(f.robot, "", m, to, "shipping early")
			if contract.CodeOf(err) != contract.Forbidden {
				t.Fatalf("agent override: %v", err)
			}
			_, err = f.override(f.alice, "", m, to, "shipping early")
			d, _ := errs.DetailsOf(err)
			id := f.approve(err)
			shown := must[string](t)(func() (string, error) {
				s, err := f.stepUps.Get(ctx, f.alice.AccountID, d.StepUpID)
				return s.Description, err
			}())
			if !strings.Contains(shown, left.Ref) || !strings.Contains(shown, "shipping early") {
				t.Errorf("step-up shows %q", shown)
			}
			_, err = f.override(f.alice, id, m, to, "another reason")
			wantError(t, err, contract.StepUpRequired, "step_up")
			extra := f.ticketIn(e)
			_, err = f.override(f.alice, id, m, to, "shipping early")
			wantError(t, err, contract.StepUpRequired, "step_up")
			if n := len(f.securityEvents(EventMergeOverride)); n != 0 {
				t.Errorf("refused overrides left %d security events", n)
			}
			f.closeTicket(extra)
			tk := must[ticket.Ticket](t)(f.override(f.alice, id, m, to, " shipping early "))
			wantState := Open
			if to == "closed" {
				wantState = Closed
				if !tk.Closed || tk.CloseReason != "shipping early" {
					t.Errorf("closed = %+v", tk)
				}
			} else if tk.Column != ticket.Done || tk.Closed || tk.DoneAt.IsZero() {
				t.Errorf("done = %+v", tk)
			}
			if got := f.show(e.Ref).State; got != wantState {
				t.Errorf("epic is %s, want %s", got, wantState)
			}
			if f.ticket(left.Ref).Closed {
				t.Error("the override closed the unfinished ticket")
			}
			f.wantMerge(e, MergeDone, 0)
			events := f.securityEvents(EventMergeOverride)
			if len(events) != 1 || events[0].AccountName != "alice" || events[0].BoardKey != "GJ" || string(events[0].Details) != `{"ticket":"GJ-2","to":"`+to+`","reason":"shipping early","unfinished":["GJ-1"]}` {
				t.Errorf("security events = %+v", events)
			}
			if got := f.text(`SELECT json_extract(new_value, '$.reason') FROM activity WHERE action = 'ticket.merge_override'`); got != "shipping early" {
				t.Errorf("recorded reason = %s", got)
			}
		})
	}
}

func TestMergeOverrideRefusals(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	blocker := f.ticketIn(e)
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	check := func(id, to, reason string, code contract.Code, field string) {
		t.Helper()
		_, err := f.override(f.alice, "", id, to, reason)
		wantError(t, err, code, field)
	}
	check(m, "ready", "why", contract.InvalidInput, ticket.FieldTo)
	check(m, "done", " ", contract.InvalidInput, FieldReason)
	check(m, "done", "key ghp_"+strings.Repeat("a1B2", 9), contract.PossibleSecret, FieldReason)
	check(blocker.Ref, "done", "why", contract.Conflict, "ticket")
	f.move(blocker, ticket.Done)
	check(m, "done", "why", contract.Conflict, "ticket")
	f.move(f.ticket(m), ticket.Done)
	f.move(blocker, ticket.Backlog)
	check(m, "done", "why", contract.Conflict, "ticket")
	f.move(blocker, ticket.Done)
	f.closeTicket(f.ticket(m))
	check(m, "closed", "why", contract.Conflict, "ticket")
}

func TestRemovingTheBranch(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	tk := f.ticketIn(e)
	f.move(tk, ticket.Done)
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	f.move(f.ticket(m), ticket.Ready)
	f.claim(f.ticket(m), f.robot)
	f.unchanged("removing the branch under a claim", func() {
		_, err := f.svc.SetBranch(ctx, actor(f.alice), e.Ref, nil, nil)
		if d := wantError(t, err, contract.Conflict, FieldEpic); d.Holder != "robot" {
			t.Errorf("details = %+v", d)
		}
	})
	must[ticket.Ticket](t)(f.claims.Release(ctx, actor(f.robot), m, "ready"))
	must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, nil, nil))
	old := f.ticket(m)
	if !old.Closed || old.CloseReason != "no longer needed" || old.MergeTicket || len(old.BlockedBy) != 0 {
		t.Errorf("retired merge ticket = %+v", old)
	}
	if got := f.show(e.Ref); got.State != Open || got.MergeTicket != nil {
		t.Errorf("epic = %+v", got.Summary)
	}
	f.unchanged("removing no branch", func() {
		must[Epic](t)(f.svc.SetBranch(ctx, actor(f.alice), e.Ref, nil, nil))
	})
	if again := f.setBranch(e, "epic/again").MergeTicket; again == nil || again.Ref == m {
		t.Errorf("new merge ticket = %+v", again)
	}
	if got := f.text(`SELECT COUNT(*) FROM ticket WHERE is_merge_ticket = 1`); got != "1" {
		t.Errorf("%s merge tickets", got)
	}
}

func TestClosingTheMergeTicketClosesTheEpic(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	tk := f.ticketIn(e)
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	f.move(tk, ticket.Done)
	f.move(f.ticket(m), ticket.Done)
	if f.show(e.Ref).State != Open {
		t.Error("the epic closed before its merge ticket did")
	}
	must[ticket.Ticket](t)(f.tickets.Close(ctx, actor(f.robot), m, ticket.Closing{}))
	if got := f.show(e.Ref); got.State != Closed || got.ClosedBy != "robot" || got.ClosedAt.IsZero() || got.Revision != 3 {
		t.Errorf("epic = %+v", got.Summary)
	}
	if got := f.text(`SELECT message FROM activity WHERE action = 'epic.close'`); got != "Closed epic GJ-E1: its merge ticket GJ-2 was closed" {
		t.Errorf("history = %s", got)
	}
	if got := f.text(`SELECT json_extract(change, '$.state') || json_extract(change, '$.revision') FROM board_event WHERE entity = 'epic' ORDER BY seq DESC LIMIT 1`); got != "closed3" {
		t.Errorf("event = %s", got)
	}
	_, err := f.svc.SetBranch(ctx, actor(f.alice), e.Ref, ptr("epic/x"), nil)
	wantError(t, err, contract.Conflict, FieldEpic)
	_, err = f.svc.SetBranch(ctx, actor(f.alice), e.Ref, nil, nil)
	wantError(t, err, contract.Conflict, FieldEpic)
}

func TestAutoClosingTheMergeTicketClosesTheEpic(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	tk := f.ticketIn(e)
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, 'auto_close_after_ms', '1000', 1)`, f.board)
	f.move(tk, ticket.Done)
	f.exec(`UPDATE ticket SET done_itime = 9000 WHERE id = ?`, tk.ID)
	must[bool](t)(f.tickets.AutoClose(ctx, 6000))
	if got := f.show(e.Ref); got.State != Open {
		t.Error("the epic closed before its merge ticket landed")
	}
	f.move(f.ticket(m), ticket.Done)
	late := f.ticketIn(e)
	must[bool](t)(f.tickets.AutoClose(ctx, 6000))
	if got := f.show(e.Ref); got.State != Closed || got.ClosedBy != "" || got.ClosedAt.IsZero() {
		t.Errorf("epic = %+v", got.Summary)
	}
	if got := f.text(`SELECT message FROM activity WHERE action = 'epic.close' AND actor_id IS NULL`); got != "Closed epic GJ-E1: its merge ticket GJ-2 was closed" {
		t.Errorf("history = %s", got)
	}
	if f.ticket(tk.Ref).Closed || f.ticket(late.Ref).Closed {
		t.Error("another ticket of the epic was closed with its merge ticket")
	}
}

func TestClosingAnEpicEarlyClosesItsMergeTicketLast(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	m := f.setBranch(e, "epic/login").MergeTicket.Ref
	f.ticketIn(e)
	outside := f.loose()
	must[ticket.Ticket](t)(f.tickets.AddDependency(ctx, actor(f.alice), m, outside.Ref))
	_, err := f.svc.Close(ctx, actor(f.alice), e.Ref, true)
	wantError(t, err, contract.Blocked, "")
	f.closeTicket(outside)
	closed := must[Epic](t)(f.svc.Close(ctx, actor(f.alice), e.Ref, true))
	if closed.State != Closed || closed.Progress.Closed != 2 || f.text(`SELECT COUNT(*) FROM activity WHERE action = 'epic.close'`) != "1" {
		t.Errorf("closed = %+v", closed.Summary)
	}
}

func TestSetBranchRefusals(t *testing.T) {
	f := newFixture(t)
	e := f.epic("Login")
	for _, c := range []struct {
		name         string
		who          auth.Principal
		id           string
		branch, base *string
		code         contract.Code
		field        string
	}{
		{"agent sets", f.robot, e.Ref, ptr("epic/x"), nil, contract.Forbidden, ""},
		{"agent removes", f.robot, e.Ref, nil, nil, contract.Forbidden, ""},
		{"stranger", f.other, e.Ref, ptr("epic/x"), nil, contract.NotFound, FieldEpic},
		{"nobody", auth.Principal{}, e.Ref, ptr("epic/x"), nil, contract.IdentityNotResolved, ""},
		{"unknown epic", f.alice, "GJ-E9", ptr("epic/x"), nil, contract.NotFound, FieldEpic},
		{"bad branch", f.alice, e.Ref, ptr("a b"), nil, contract.InvalidInput, FieldBranch},
		{"empty branch", f.alice, e.Ref, ptr(""), nil, contract.InvalidInput, FieldBranch},
		{"bad base", f.alice, e.Ref, ptr("epic/x"), ptr("a..b"), contract.InvalidInput, FieldBaseBranch},
		{"base without a branch", f.alice, e.Ref, nil, ptr("main"), contract.InvalidInput, FieldBaseBranch},
		{"branch is its own base", f.alice, e.Ref, ptr("main"), nil, contract.InvalidInput, FieldBranch},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.unchanged(c.name, func() {
				_, err := f.svc.SetBranch(ctx, actor(c.who), c.id, c.branch, c.base)
				wantError(t, err, c.code, c.field)
			})
		})
	}
}

func TestAnAgentThatLostTheMergeTicketStillWorksInTheEpic(t *testing.T) {
	f := newFixture(t)
	e := f.setBranch(f.epic("Login"), "epic/login")
	merge := f.ticket(e.MergeTicket.Ref)
	f.move(merge, ticket.Ready)
	f.claim(merge, f.robot)
	if _, err := f.claims.Takeover(ctx, actor(f.alice), merge.Ref, true); err != nil {
		t.Fatal(err)
	}
	_, err := f.tickets.AddComment(ctx, actor(f.robot), merge.Ref, ticket.CommentText{Body: "Still here"})
	wantError(t, err, contract.TakenOver, "")
	tk, err := f.tickets.Create(ctx, actor(f.robot), "GJ", ticket.Fields{Title: "Follow-up", Epic: e.Ref})
	if err != nil {
		t.Fatalf("create in the epic: %v", err)
	}
	if left := f.join(tk, ""); left.Epic != nil {
		t.Errorf("epic = %+v, want none", left.Epic)
	}
}
