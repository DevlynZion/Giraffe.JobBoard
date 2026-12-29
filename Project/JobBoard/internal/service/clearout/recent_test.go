package clearout

import (
	"context"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func (f *fixture) recent() []Recent {
	f.t.Helper()
	found, err := f.svc.Recent(context.Background(), alice, "GJ")
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

func TestRecentClearoutsSayHowLongTheyCanBeUndone(t *testing.T) {
	f := newFixture(t)
	f.sample()
	if found := f.recent(); len(found) != 0 {
		t.Fatalf("before any clear-out: %+v", found)
	}
	first := f.run(Choice{ClosedBefore: "2026-04-02"})
	f.itime += int64(time.Hour / time.Millisecond)
	second := f.run(Choice{All: true})

	found := f.recent()
	if len(found) != 2 || found[0].ID != second.ID || found[1].ID != first.ID {
		t.Fatalf("recent = %+v, want the newest first", found)
	}
	if r := found[0]; r.Board != "GJ" || r.Counts != second.Counts || !r.ClosedBefore.IsZero() || r.CreatedBy != "alice" || r.UndoLeft != 7*day || !r.Undoable() {
		t.Errorf("second = %+v", r)
	}
	if r := found[1]; r.UndoLeft != 7*day-time.Hour || !r.ClosedBefore.Equal(first.ClosedBefore) || !r.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("first = %+v", r)
	}

	if _, err := f.undo(second.ID, second.Counts.String()); err != nil {
		t.Fatal(err)
	}
	f.itime += graceMs
	found = f.recent()
	if r := found[0]; r.UndoneBy != "alice" || !r.UndoneAt.Equal(f.now) || r.Undoable() {
		t.Errorf("undone = %+v", r)
	}
	if r := found[1]; r.UndoLeft != 0 || r.Undoable() || !r.UndoneAt.IsZero() {
		t.Errorf("after the grace period = %+v", r)
	}
}

func TestTheGracePeriodEndsWhenUndoIsRefused(t *testing.T) {
	f := newFixture(t)
	f.sample()
	c := f.run(june)
	f.itime = 1000 + graceMs - 1
	if r := f.recent()[0]; r.UndoLeft != time.Millisecond {
		t.Errorf("one millisecond before the end = %+v", r)
	}
	f.itime++
	if r := f.recent()[0]; r.Undoable() {
		t.Errorf("at the end = %+v", r)
	}
	_, err := f.undo(c.ID, "")
	wantCode(t, err, contract.Conflict, "grace period is over")
}

func TestRecentClearoutsAreLimitedAndOfOneBoard(t *testing.T) {
	f := newFixture(t)
	for range RecentRows + 5 {
		f.exec(`INSERT INTO clearout (board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (1, 1, 0, 1, 5), (2, 1, 0, 1, 5)`)
	}
	found := f.recent()
	if len(found) != RecentRows {
		t.Errorf("%d rows, want %d", len(found), RecentRows)
	}
	for _, r := range found {
		if r.ID%2 == 0 {
			t.Errorf("clear-out %d is of another board", r.ID)
		}
	}
	for name, who := range map[string]auth.Principal{"agent": robot, "no administrative scope": envUser} {
		if _, err := f.svc.Recent(context.Background(), who, "GJ"); contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := f.svc.Recent(context.Background(), alice, "NO")
	wantCode(t, err, contract.NotFound, "no such board")
}
