package claim

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const longWait = 30 * time.Second

type outcome struct {
	who     string
	claimed Claimed
	err     error
}

type waitFixture struct {
	*fixture
	waiters  *events.Waiters
	epics    *epic.Service
	attempts atomic.Int64
	results  chan outcome
}

func newWaitFixture(t *testing.T) *waitFixture {
	t.Helper()
	f := &waitFixture{fixture: newFixture(t), results: make(chan outcome, 100)}
	f.waiters = events.NewWaiters(f.st, nil)
	f.waiters.Attach(f.svc.pipeline)
	f.svc.WaitWith(f.waiters)
	f.epics = epic.New(f.st, f.svc.pipeline, f.tickets, nil)
	f.svc.itime = func() int64 {
		f.attempts.Add(1)
		return f.itime
	}
	return f
}

func (f *waitFixture) create(column ticket.Column, title string) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "GJ", ticket.Fields{Title: title, Column: string(column)}))
}

func (f *waitFixture) start(ctx context.Context, p auth.Principal, filter NextFilter, wait time.Duration) {
	go func() {
		c, err := f.svc.ClaimNextWait(ctx, f.actor(p), "gj", filter, Options{}, wait)
		f.results <- outcome{who: p.Name, claimed: c, err: err}
	}()
}

func (f *waitFixture) wait(p auth.Principal, filter NextFilter) {
	f.t.Helper()
	parked := f.waiters.Parked(f.board)
	f.start(f.t.Context(), p, filter, longWait)
	f.wantParked(parked + 1)
}

func (f *waitFixture) wantParked(n int) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.waiters.Parked(f.board) != n {
		if time.Now().After(deadline) {
			f.t.Fatalf("%d requests are waiting, want %d", f.waiters.Parked(f.board), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *waitFixture) next() outcome {
	f.t.Helper()
	select {
	case o := <-f.results:
		return o
	case <-time.After(10 * time.Second):
		f.t.Fatal("no waiting request was answered")
		return outcome{}
	}
}

func (f *waitFixture) wantClaim(who string, tk ticket.Ticket) {
	f.t.Helper()
	if o := f.next(); o.err != nil || o.who != who || o.claimed.Ticket.ID != tk.ID {
		f.t.Fatalf("%s got %q (%v), want %s to get %s", o.who, o.claimed.Ticket.Ref, o.err, who, tk.Ref)
	}
}

func (f *waitFixture) wantAttempts(n int64) {
	f.t.Helper()
	if got := f.attempts.Load(); got != n {
		f.t.Errorf("claim attempts = %d, want %d", got, n)
	}
}

func (f *waitFixture) wantDistinct(n int) {
	f.t.Helper()
	won := map[int64]bool{}
	for range n {
		o := f.next()
		if o.err != nil || won[o.claimed.Ticket.ID] {
			f.t.Fatalf("%s got %q again or failed: %v", o.who, o.claimed.Ticket.Ref, o.err)
		}
		won[o.claimed.Ticket.ID] = true
	}
}

func (f *waitFixture) mergeTicket() (blocker, merge ticket.Ticket) {
	f.t.Helper()
	ctx, a := context.Background(), f.actor(f.alice)
	e, err := f.epics.Create(ctx, a, "GJ", epic.Fields{Title: "Login"})
	if err != nil {
		f.t.Fatal(err)
	}
	blocker = f.must(f.tickets.Create(ctx, a, "GJ", ticket.Fields{Title: "Last", Epic: e.Ref}))
	branch := "epic/login"
	e, err = f.epics.SetBranch(ctx, a, e.Ref, &branch, nil)
	if err != nil || e.MergeTicket == nil {
		f.t.Fatalf("epic = %+v, %v", e, err)
	}
	return blocker, f.must(f.tickets.Show(ctx, f.alice.AccountID, e.MergeTicket.Ref))
}

func TestThreeApprovalsWakeThreeOfTenWaiters(t *testing.T) {
	f := newWaitFixture(t)
	var backlog []ticket.Ticket
	for i := range 3 {
		backlog = append(backlog, f.create(ticket.Backlog, fmt.Sprintf("Ticket %d", i)))
	}
	for _, p := range f.agents(10) {
		f.wait(p, NextFilter{})
	}
	f.wantAttempts(10)
	for _, tk := range backlog {
		f.move(f.alice, tk, ticket.Ready)
	}
	f.wantDistinct(3)
	f.wantParked(7)
	f.wantAttempts(13)
}

func TestABlockerThatFinishesHandsItsTicketsOutOneEach(t *testing.T) {
	for name, finish := range map[string]func(f *waitFixture, blocker ticket.Ticket){
		"done": func(f *waitFixture, blocker ticket.Ticket) { f.move(f.alice, blocker, ticket.Done) },
		"closed": func(f *waitFixture, blocker ticket.Ticket) {
			f.must(f.tickets.Close(context.Background(), f.actor(f.alice), blocker.Ref, ticket.Closing{}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWaitFixture(t)
			blocker := f.create(ticket.Backlog, "Blocker")
			for i := range 3 {
				tk := f.create(ticket.Backlog, fmt.Sprintf("Blocked %d", i))
				f.must(f.tickets.AddDependency(context.Background(), f.actor(f.alice), tk.Ref, blocker.Ref))
				f.move(f.alice, tk, ticket.Ready)
			}
			for _, p := range f.agents(5) {
				f.wait(p, NextFilter{})
			}
			finish(f, blocker)
			f.wantDistinct(3)
			f.wantParked(2)
			f.wantAttempts(8)
		})
	}
}

func TestTheFirstInLineGetsTheTicketThatBecomesFree(t *testing.T) {
	ctx := context.Background()
	for name, free := range map[string]func(f *waitFixture) ticket.Ticket{
		"created": func(f *waitFixture) ticket.Ticket { return f.create(ticket.Ready, "New") },
		"released": func(f *waitFixture) ticket.Ticket {
			tk := f.create(ticket.Backlog, "Held")
			f.mustClaim(f.bob, tk, Options{})
			f.must(f.release(f.bob, tk, "ready"))
			return tk
		},
		"unblocked": func(f *waitFixture) ticket.Ticket {
			blocker, tk := f.create(ticket.Backlog, "Blocker"), f.create(ticket.Backlog, "Blocked")
			f.must(f.tickets.AddDependency(ctx, f.actor(f.alice), tk.Ref, blocker.Ref))
			f.move(f.alice, tk, ticket.Ready)
			f.must(f.tickets.RemoveDependency(ctx, f.actor(f.alice), tk.Ref, blocker.Ref))
			return tk
		},
		"reopened": func(f *waitFixture) ticket.Ticket {
			tk := f.create(ticket.Backlog, "Closed")
			f.must(f.tickets.Close(ctx, f.actor(f.alice), tk.Ref, ticket.Closing{}))
			return f.must(f.tickets.Reopen(ctx, f.actor(f.alice), tk.Ref, "ready"))
		},
		"merge ticket after the last ticket is done": func(f *waitFixture) ticket.Ticket {
			tk, merge := f.mergeTicket()
			f.move(f.alice, tk, ticket.Done)
			return merge
		},
		"merge ticket after the last ticket is closed": func(f *waitFixture) ticket.Ticket {
			tk, merge := f.mergeTicket()
			f.must(f.tickets.Close(ctx, f.actor(f.alice), tk.Ref, ticket.Closing{}))
			return merge
		},
		"merge ticket after the last ticket left": func(f *waitFixture) ticket.Ticket {
			tk, merge := f.mergeTicket()
			if _, err := f.epics.SetTicketEpic(ctx, f.actor(f.alice), tk.Ref, ""); err != nil {
				f.t.Fatal(err)
			}
			return merge
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWaitFixture(t)
			f.wait(f.robot, NextFilter{})
			f.wait(f.other, NextFilter{})
			f.wantClaim("robot", free(f))
			f.wantParked(1)
		})
	}
}

func TestAStaleReleaseWakesAWaiter(t *testing.T) {
	f := newWaitFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.other, tk, Options{})
	f.wait(f.robot, NextFilter{})
	f.exec(`UPDATE claim SET last_seen_itime = 1 WHERE ticket_id = ?`, tk.ID)
	if _, err := NewStaleReleaser(f.st, f.svc.pipeline).Run(context.Background(), 3*time.Hour.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	f.wantClaim("robot", tk)
}

func TestAFilterMismatchPassesTheWakeUpOn(t *testing.T) {
	f := newWaitFixture(t)
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, ?, 1, 'Epic', 1, 1)`, f.board)
	f.wait(f.robot, NextFilter{Epic: "GJ-E1"})
	f.wait(f.other, NextFilter{})
	f.wantClaim("other", f.create(ticket.Ready, "Outside"))
	f.wantParked(1)
	f.wantAttempts(4)
	inside := f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "GJ", ticket.Fields{Title: "Inside", Column: "ready", Epic: "GJ-E1"}))
	f.wantClaim("robot", inside)
	f.wantParked(0)
}

func TestEditsOfAReadyTicketWakeOnlyWhenTheyMayMatter(t *testing.T) {
	f := newWaitFixture(t)
	f.catalogue()
	f.exec(`UPDATE account SET agent_product_id = ? WHERE id = ?`, claudeID, f.robot.AccountID)
	tk := f.create(ticket.Ready, "For Codex")
	f.exec(`UPDATE ticket SET ai_product_id = ? WHERE id = ?`, codexID, tk.ID)
	f.wait(f.robot, NextFilter{OnlyMine: true})
	edit := func(patch ticket.Patch) {
		t.Helper()
		f.must(f.tickets.Edit(context.Background(), f.actor(f.alice), tk.Ref, patch, f.show(tk).Revision))
	}
	title, priority, anyAgent := "Renamed", "high", ""
	edit(ticket.Patch{Title: &title})
	f.wantParked(1)
	f.wantAttempts(1)
	edit(ticket.Patch{Priority: &priority})
	f.wantParked(1)
	f.wantAttempts(2)
	edit(ticket.Patch{AIAgent: &anyAgent})
	f.wantClaim("robot", tk)
}

func TestAWaitWithoutWorkEndsWithNoWork(t *testing.T) {
	f := newWaitFixture(t)
	began := time.Now()
	_, err := f.svc.ClaimNextWait(context.Background(), f.actor(f.robot), "GJ", NextFilter{}, Options{}, 50*time.Millisecond)
	wantCode(t, err, contract.NoWork)
	if took := time.Since(began); took < 50*time.Millisecond {
		t.Errorf("the wait ended after %v", took)
	}
	f.wantParked(0)
	f.wantAttempts(1)
}

func TestADisconnectedWaiterLeavesTheLine(t *testing.T) {
	f := newWaitFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.start(ctx, f.robot, NextFilter{}, longWait)
	f.wantParked(1)
	f.wait(f.other, NextFilter{})
	cancel()
	if o := f.next(); o.who != "robot" || o.err == nil {
		t.Fatalf("outcome = %+v", o)
	}
	f.wantParked(1)
	f.wantClaim("other", f.create(ticket.Ready, "Work"))
	f.wantParked(0)
}

func TestAnAccountDisabledWhileItWaitsGetsNothing(t *testing.T) {
	f := newWaitFixture(t)
	f.wait(f.robot, NextFilter{})
	f.wait(f.other, NextFilter{})
	f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.robot.AccountID)
	tk := f.create(ticket.Ready, "Work")
	var refused, claimed outcome
	for range 2 {
		if o := f.next(); o.who == "robot" {
			refused = o
		} else {
			claimed = o
		}
	}
	wantCode(t, refused.err, contract.IdentityNotResolved)
	if claimed.err != nil || claimed.claimed.Ticket.ID != tk.ID {
		t.Errorf("the next in line got %+v", claimed)
	}
}

func TestARevokedOrExpiredCredentialNoLongerCounts(t *testing.T) {
	f := newWaitFixture(t)
	p := f.robot
	p.TokenID = f.exec(`INSERT INTO api_token (account_id, token_hash, hint, created_at) VALUES (?, x'01', 'hint', 1)`, p.AccountID)
	if err := f.svc.checkStillAllowed(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{`expires_at = 5`, `expires_at = NULL, revoked_at = 5`} {
		f.exec(`UPDATE api_token SET `+change+` WHERE id = ?`, p.TokenID)
		wantCode(t, f.svc.checkStillAllowed(context.Background(), p), contract.IdentityNotResolved)
	}
	human := f.alice
	human.SessionID = 99
	wantCode(t, f.svc.checkStillAllowed(context.Background(), human), contract.IdentityNotResolved)
}

func TestOnlyNoWorkWaits(t *testing.T) {
	f := newWaitFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.start(context.Background(), f.robot, NextFilter{}, longWait)
	f.wantClaim("robot", tk)
	for _, c := range []struct {
		p      auth.Principal
		filter NextFilter
		code   contract.Code
	}{
		{f.robot, NextFilter{}, contract.ClaimLimit},
		{f.other, NextFilter{Epic: "GJ-E9"}, contract.InvalidInput},
		{f.principal("outsider", auth.KindAgent), NextFilter{}, contract.NotFound},
		{auth.Principal{}, NextFilter{}, contract.IdentityNotResolved},
	} {
		f.start(context.Background(), c.p, c.filter, longWait)
		wantCode(t, f.next().err, c.code)
	}
	f.wantParked(0)
}

func TestTheWaitIsBounded(t *testing.T) {
	f := newWaitFixture(t)
	bound := func(waitMS int64, want time.Duration) {
		t.Helper()
		if got, err := f.svc.BoundWait(context.Background(), waitMS); err != nil || got != want {
			t.Errorf("BoundWait(%d) = %v, %v, want %v", waitMS, got, err, want)
		}
	}
	bound(0, 0)
	bound(1500, 1500*time.Millisecond)
	bound(1<<62, 90*time.Second)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('claim_next_max_wait_ms', '1000', 1)`)
	bound(1500, time.Second)
	f.svc.WaitWith(nil)
	bound(1500, 0)
}

func TestNoTicketIsMissedWhileRequestsAndTicketsArriveTogether(t *testing.T) {
	f := newWaitFixture(t)
	const total = 30
	agents := f.agents(total)
	for _, p := range agents[:total/2] {
		f.start(context.Background(), p, NextFilter{}, longWait)
	}
	for i := range total {
		f.create(ticket.Ready, fmt.Sprintf("Ticket %d", i))
		if i >= total/2 {
			f.start(context.Background(), agents[i], NextFilter{}, longWait)
		}
	}
	f.wantDistinct(total)
	f.wantParked(0)
}

func TestAWaitingRequestIsRefusedOnceMaintenanceStarts(t *testing.T) {
	f := newWaitFixture(t)
	f.wait(f.robot, NextFilter{})
	f.exec(`UPDATE instance SET maintenance = 1`)
	f.create(ticket.Ready, "Work")
	o := f.next()
	wantCode(t, o.err, contract.Maintenance)
	if n := f.count(`SELECT COUNT(*) FROM claim`); n != 0 {
		t.Errorf("claims made in maintenance mode = %d", n)
	}
}
