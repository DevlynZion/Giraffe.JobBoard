package ticket

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func (f *fixture) block(p auth.Principal, tk, blocker Ticket) (Ticket, error) {
	f.t.Helper()
	return f.svc.AddDependency(context.Background(), f.actor(p), tk.Ref, blocker.Ref)
}

func (f *fixture) mustBlock(p auth.Principal, tk, blocker Ticket) Ticket {
	f.t.Helper()
	got, err := f.block(p, tk, blocker)
	if err != nil {
		f.t.Fatalf("AddDependency(%s, %s) as %s: %v", tk.Ref, blocker.Ref, p.Name, err)
	}
	return got
}

func (f *fixture) unblock(p auth.Principal, tk, blocker Ticket) (Ticket, error) {
	f.t.Helper()
	return f.svc.RemoveDependency(context.Background(), f.actor(p), tk.Ref, blocker.Ref)
}

func (f *fixture) mustUnblock(p auth.Principal, tk, blocker Ticket) Ticket {
	f.t.Helper()
	got, err := f.unblock(p, tk, blocker)
	if err != nil {
		f.t.Fatalf("RemoveDependency(%s, %s) as %s: %v", tk.Ref, blocker.Ref, p.Name, err)
	}
	return got
}

func (f *fixture) wantUnfinished(tk Ticket, want int64) {
	f.t.Helper()
	got := f.show(tk)
	if got.UnfinishedBlockers != want || got.Blocked() != (want > 0) {
		f.t.Fatalf("%s: unfinished blockers = %d, blocked %v, want %d", tk.Ref, got.UnfinishedBlockers, got.Blocked(), want)
	}
}

func refs(related []Related) []string {
	out := make([]string, len(related))
	for i, r := range related {
		out[i] = r.Ref
	}
	return out
}

func TestAddAndRemoveDependency(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Blocked", "Open", "Finished")
	f.mustMove(f.alice, tks[2], Done, nil)
	got := f.mustBlock(f.robot, tks[0], tks[1])
	if got.Revision != 2 || got.UpdatedBy != "robot" || got.UnfinishedBlockers != 1 || !slices.Equal(refs(got.BlockedBy), []string{"GJ-2"}) {
		t.Fatalf("after add = %+v", got)
	}
	field, oldValue, newValue := f.lastActivity(tks[0], ActionEdit)
	if field != FieldBlockedBy || oldValue != "" || newValue != `"GJ-2"` {
		t.Errorf("add activity = %s %s -> %s", field, oldValue, newValue)
	}
	got = f.mustBlock(f.robot, tks[0], tks[2])
	if got.UnfinishedBlockers != 1 || len(got.BlockedBy) != 2 || got.BlockedBy[0].Finished || !got.BlockedBy[1].Finished {
		t.Fatalf("a finished blocker counts: %+v", got)
	}
	if inverse := f.show(tks[1]); !slices.Equal(refs(inverse.Blocks), []string{"GJ-1"}) || inverse.UnfinishedBlockers != 0 {
		t.Errorf("the blocker = %+v", inverse)
	}
	var change string
	if err := f.st.Task.Reader.QueryRow(`SELECT change FROM board_event WHERE entity = 'ticket' AND entity_id = ? ORDER BY seq DESC LIMIT 1`, tks[0].ID).Scan(&change); err != nil {
		t.Fatal(err)
	}
	if change != `{"blocked_by":["GJ-2","GJ-3"],"id":"GJ-1","revision":3}` {
		t.Errorf("event change = %s", change)
	}
	got = f.mustUnblock(f.robot, tks[0], tks[2])
	if got.UnfinishedBlockers != 1 || got.Revision != 4 {
		t.Errorf("after removing the finished blocker = %+v", got)
	}
	got = f.mustUnblock(f.robot, tks[0], tks[1])
	if got.UnfinishedBlockers != 0 || got.Blocked() || len(got.BlockedBy) != 0 {
		t.Errorf("after removing the open blocker = %+v", got)
	}
	field, oldValue, newValue = f.lastActivity(tks[0], ActionEdit)
	if field != FieldBlockedBy || oldValue != `"GJ-2"` || newValue != "" {
		t.Errorf("remove activity = %s %s -> %s", field, oldValue, newValue)
	}
}

func TestAddingAnExistingBlockerChangesNothing(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Blocked", "Blocker")
	f.mustBlock(f.alice, tks[0], tks[1])
	events := f.count(`SELECT COUNT(*) FROM board_event`)
	got, err := f.svc.AddDependency(context.Background(), f.actor(f.robot), "gj-1", " gj-2 ")
	if err != nil || got.Revision != 2 || got.UnfinishedBlockers != 1 || got.UpdatedBy != "alice" {
		t.Fatalf("added again = %+v, %v", got, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != events {
		t.Errorf("no-op add wrote %d board events", n-events)
	}
}

func TestDependencyCyclesAreRejected(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B", "C")
	a, b, c := tks[0], tks[1], tks[2]
	_, err := f.block(f.alice, a, a)
	wantField(t, err, contract.InvalidInput, FieldBlocker)
	f.mustBlock(f.alice, a, b)
	_, err = f.block(f.alice, b, a)
	wantField(t, err, contract.Conflict, FieldBlocker)
	f.mustBlock(f.alice, b, c)
	_, err = f.block(f.alice, c, a)
	wantField(t, err, contract.Conflict, FieldBlocker)
	f.mustBlock(f.alice, a, c)
	if n := f.count(`SELECT COUNT(*) FROM dependency`); n != 3 {
		t.Errorf("dependencies = %d, want 3", n)
	}
	f.wantUnfinished(c, 0)
	f.mustUnblock(f.alice, a, b)
	f.mustUnblock(f.alice, a, c)
	f.mustBlock(f.alice, c, a)
}

func TestDependencyRefusals(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Work", "Blocker")
	elsewhere := f.addBoard("ZZ", "main")
	f.member(elsewhere, f.alice.AccountID, false)
	if _, err := f.svc.Create(context.Background(), f.actor(f.alice), "ZZ", Fields{Title: "Elsewhere"}); err != nil {
		t.Fatal(err)
	}
	f.mustBlock(f.alice, tks[0], tks[1])
	for _, c := range []struct {
		name         string
		p            auth.Principal
		id, blocker  string
		add, remove  contract.Code
		addF, removF string
	}{
		{"another board", f.alice, "GJ-1", "ZZ-1", contract.InvalidInput, contract.NotFound, FieldBlocker, FieldBlocker},
		{"a missing blocker", f.alice, "GJ-1", "GJ-99", contract.InvalidInput, contract.NotFound, FieldBlocker, FieldBlocker},
		{"a malformed blocker", f.alice, "GJ-1", "x", contract.InvalidInput, contract.InvalidInput, FieldBlocker, FieldBlocker},
		{"a malformed ticket", f.alice, "x", "GJ-2", contract.InvalidInput, contract.InvalidInput, "ticket", "ticket"},
		{"a missing ticket", f.alice, "GJ-99", "GJ-2", contract.NotFound, contract.NotFound, "ticket", "ticket"},
		{"a non-member", f.other, "GJ-1", "GJ-2", contract.NotFound, contract.NotFound, "ticket", "ticket"},
		{"no identity", auth.Principal{}, "GJ-1", "GJ-2", contract.IdentityNotResolved, contract.IdentityNotResolved, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.svc.AddDependency(context.Background(), f.actor(c.p), c.id, c.blocker)
			wantField(t, err, c.add, c.addF)
			_, err = f.svc.RemoveDependency(context.Background(), f.actor(c.p), c.id, c.blocker)
			wantField(t, err, c.remove, c.removF)
		})
	}
	f.wantUnfinished(tks[0], 1)
}

func TestUnfinishedBlockersFollowTheBlocker(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Blocker", "Other blocker", "Blocked", "Also blocked")
	blocker, first, second := tks[0], tks[2], tks[3]
	f.mustBlock(f.alice, first, blocker)
	f.mustBlock(f.alice, first, tks[1])
	f.mustBlock(f.alice, second, blocker)
	for _, step := range []struct {
		name   string
		change func()
		open   int64
	}{
		{"enters Done", func() { f.mustMove(f.alice, blocker, Done, nil) }, 0},
		{"leaves Done", func() { f.mustMove(f.alice, blocker, Backlog, nil) }, 1},
		{"moves between open columns", func() { f.mustMove(f.alice, blocker, Ready, nil) }, 1},
		{"is closed", func() { f.mustClose(f.alice, blocker, "") }, 0},
		{"is reopened", func() { f.mustReopen(f.alice, blocker, "") }, 1},
		{"enters Done again", func() { f.mustMove(f.alice, blocker, Done, nil) }, 0},
		{"is closed in Done", func() { f.mustClose(f.alice, blocker, "") }, 0},
		{"is reopened into Done", func() { f.mustReopen(f.alice, blocker, Done) }, 0},
	} {
		step.change()
		t.Log(step.name)
		f.wantUnfinished(first, step.open+1)
		f.wantUnfinished(second, step.open)
	}
}

func TestReopeningABlockerLeavesWorkInProgress(t *testing.T) {
	for _, column := range []Column{InProgress, Review} {
		t.Run(string(column), func(t *testing.T) {
			f := newFixture(t)
			blocker := f.mustCreate(f.alice, Fields{Title: "Blocker"})
			tk := f.createIn(column, "Work")
			f.mustBlock(f.alice, tk, blocker)
			f.mustClose(f.alice, blocker, "")
			f.claim(tk, f.robot, "claim")
			before := f.show(tk)
			f.mustReopen(f.alice, blocker, "")
			got := f.show(tk)
			if got.Column != column || got.Claim == nil || got.Claim.Holder != "robot" || got.Rank != before.Rank || !got.Blocked() {
				t.Errorf("after the reopen = %+v", got)
			}
		})
	}
}

func TestRemovingADependencyInReadyNeedsApprovalRights(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Work", "Blocker")
	tk, blocker := tks[0], tks[1]
	f.mustMove(f.alice, tk, Ready, nil)
	f.mustBlock(f.robot, tk, blocker)
	_, err := f.unblock(f.robot, tk, blocker)
	wantCode(t, err, contract.Forbidden)
	f.wantUnfinished(tk, 1)
	for _, p := range []auth.Principal{f.triage, f.alice} {
		if got := f.mustUnblock(p, tk, blocker); got.Column != Ready || got.Blocked() {
			t.Errorf("removed by %s = %+v", p.Name, got)
		}
		f.mustBlock(f.robot, tk, blocker)
	}
	f.setting("policy_agents_approve_ready", "true")
	f.mustUnblock(f.robot, tk, blocker)
}

func TestDependenciesOfAHeldTicketAreForItsHolderAndHumans(t *testing.T) {
	for _, kind := range []string{"claim", "review_hold"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			tks := f.mustCreateMany("Work", "Blocker")
			tk, blocker := tks[0], tks[1]
			f.claim(tk, f.robot, kind)
			for _, p := range []auth.Principal{f.robot, f.alice} {
				_, err := f.block(f.triage, tk, blocker)
				wantCode(t, err, contract.Forbidden)
				f.mustBlock(p, tk, blocker)
				_, err = f.unblock(f.triage, tk, blocker)
				wantCode(t, err, contract.Forbidden)
				if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
					t.Errorf("holder = %q, want robot", d.Holder)
				}
				f.mustUnblock(p, tk, blocker)
			}
		})
	}
}

func TestAutomaticDependenciesStay(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Merge", "Work")
	f.mustBlock(f.alice, tks[0], tks[1])
	f.exec(`UPDATE dependency SET automatic = 1`)
	_, err := f.unblock(f.alice, tks[0], tks[1])
	wantField(t, err, contract.Forbidden, FieldBlocker)
	f.wantUnfinished(tks[0], 1)
}

func TestKeyedDependencyRetryReplaysTheResult(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Work", "Blocker")
	f.mustBlock(f.alice, tks[0], tks[1])
	a := f.actor(f.alice)
	a.Meta.RequestKey, a.Meta.RequestHash = "unblock-1", write.RequestHash("DELETE", "/dependencies", nil)
	for range 2 {
		got, err := f.svc.RemoveDependency(context.Background(), a, tks[0].Ref, tks[1].Ref)
		if err != nil || got.Blocked() || got.Revision != 3 {
			t.Fatalf("remove = revision %d, blocked %v, %v", got.Revision, got.Blocked(), err)
		}
	}
}

func TestConcurrentOppositeDependenciesNeverMakeACycle(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B")
	results := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			_, results[i] = f.svc.AddDependency(context.Background(), f.actor(f.alice), tks[i].Ref, tks[1-i].Ref)
		})
	}
	wg.Wait()
	if (results[0] == nil) == (results[1] == nil) {
		t.Fatalf("results = %v, want exactly one refused", results)
	}
	for _, err := range results {
		if err != nil {
			wantField(t, err, contract.Conflict, FieldBlocker)
		}
	}
}

type edge struct {
	ticket, blocker int
}

type graph map[edge]bool

func (g graph) reaches(from, to int) bool {
	if from == to {
		return true
	}
	for e := range g {
		if e.ticket == from && g.reaches(e.blocker, to) {
			return true
		}
	}
	return false
}

func TestUnfinishedBlockersMatchARecountAfterRandomChanges(t *testing.T) {
	const size, steps = 7, 150
	for seed := range uint64(4) {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			random := rand.New(rand.NewPCG(seed, 39))
			tks := f.mustCreateMany("1", "2", "3", "4", "5", "6", "7")
			edges := graph{}
			finished := make([]bool, size)
			closed := make([]bool, size)
			for step := range steps {
				i, j := random.IntN(size), random.IntN(size)
				link := edge{i, j}
				column := []Column{Backlog, Ready, Review, Done}[random.IntN(4)]
				var err error
				var want contract.Code
				var did string
				switch op := random.IntN(7); op {
				case 0, 1, 2:
					did = fmt.Sprintf("block %d by %d", i+1, j+1)
					_, err = f.block(f.alice, tks[i], tks[j])
					switch {
					case i == j:
						want = contract.InvalidInput
					case edges[link]:
					case edges.reaches(j, i):
						want = contract.Conflict
					default:
						edges[link] = true
					}
				case 3:
					did = fmt.Sprintf("unblock %d by %d", i+1, j+1)
					_, err = f.unblock(f.alice, tks[i], tks[j])
					if !edges[link] {
						want = contract.NotFound
					}
					delete(edges, link)
				case 4, 5:
					did = fmt.Sprintf("move %d to %s", i+1, column)
					_, err = f.move(f.alice, tks[i], column, nil)
					if closed[i] {
						want = contract.Conflict
					} else {
						finished[i] = column == Done
					}
				case 6:
					if closed[i] {
						did = fmt.Sprintf("reopen %d in %s", i+1, column)
						_, err = f.reopen(f.alice, tks[i], column)
						closed[i], finished[i] = false, column == Done
					} else {
						did = fmt.Sprintf("close %d", i+1)
						_, err = f.close(f.alice, tks[i], "")
						closed[i] = true
					}
				}
				if got := contract.CodeOf(err); err != nil && got != want || err == nil && want != "" {
					t.Fatalf("step %d, %s: error = %v, want code %q", step, did, err, want)
				}
				for k, tk := range tks {
					var open int64
					for e := range edges {
						if e.ticket == k && !finished[e.blocker] && !closed[e.blocker] {
							open++
						}
					}
					if got := f.count(`SELECT unfinished_blockers FROM ticket WHERE id = ?`, tk.ID); got != open {
						t.Fatalf("step %d, %s: %s has unfinished_blockers %d, a recount gives %d", step, did, tk.Ref, got, open)
					}
				}
			}
		})
	}
}
