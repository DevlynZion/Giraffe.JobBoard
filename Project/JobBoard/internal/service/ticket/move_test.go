package ticket

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

func (f *fixture) move(p auth.Principal, tk Ticket, to Column, position *Position) (Ticket, error) {
	f.t.Helper()
	return f.svc.Move(context.Background(), f.actor(p), tk.Ref, string(to), position)
}

func (f *fixture) mustMove(p auth.Principal, tk Ticket, to Column, position *Position) Ticket {
	f.t.Helper()
	got, err := f.move(p, tk, to, position)
	if err != nil {
		f.t.Fatalf("Move(%s, %s, %+v) as %s: %v", tk.Ref, to, position, p.Name, err)
	}
	return got
}

func (f *fixture) mustCreateMany(titles ...string) []Ticket {
	f.t.Helper()
	out := make([]Ticket, len(titles))
	for i, title := range titles {
		out[i] = f.mustCreate(f.alice, Fields{Title: title})
	}
	return out
}

func (f *fixture) wantOrder(column Column, want ...int64) {
	f.t.Helper()
	var got []int64
	err := f.st.ReadTx(context.Background(), func(q *store.Queries) error {
		var err error
		got, err = q.ListColumnTicketNumbers(context.Background(), db.ListColumnTicketNumbersParams{BoardID: f.board, Stage: string(column)})
		return err
	})
	if err != nil {
		f.t.Fatalf("ListColumnTicketNumbers: %v", err)
	}
	if !slices.Equal(got, want) {
		f.t.Fatalf("%s order = %v, want %v", column, got, want)
	}
}

func (f *fixture) doneTimes(tk Ticket) (at, itime sql.NullInt64) {
	f.t.Helper()
	if err := f.st.Task.Reader.QueryRow(`SELECT done_at, done_itime FROM ticket WHERE id = ?`, tk.ID).Scan(&at, &itime); err != nil {
		f.t.Fatalf("read done times: %v", err)
	}
	return at, itime
}

func TestMoveIntoReadyNeedsApprovalRights(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.robot, Fields{Title: "Work"})
	_, err := f.move(f.robot, tk, Ready, nil)
	wantCode(t, err, contract.Forbidden)
	if got := f.mustMove(f.robot, tk, Backlog, nil); got.Column != Backlog || got.Revision != 1 || got.ApprovedBy != "" {
		t.Fatalf("after a refused move: %+v", got)
	}
	got := f.mustMove(f.triage, tk, Ready, nil)
	if got.Column != Ready || got.ApprovedBy != "sorter" || got.ApprovedAt.IsZero() || got.Revision != 2 || got.UpdatedBy != "sorter" {
		t.Fatalf("after triage approval: %+v", got)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionMove)
	if field != FieldColumn || oldValue != `"backlog"` || newValue != `"ready"` {
		t.Errorf("move activity = %s %s -> %s", field, oldValue, newValue)
	}
	first := got.ApprovedAt
	back := f.mustMove(f.robot, tk, Backlog, nil)
	if back.ApprovedBy != "sorter" || !back.ApprovedAt.Equal(first) {
		t.Errorf("last approval after leaving Ready = %s at %s", back.ApprovedBy, back.ApprovedAt)
	}
	got = f.mustMove(f.alice, tk, Ready, nil)
	if got.ApprovedBy != "alice" || !got.ApprovedAt.After(first) {
		t.Errorf("second approval = %s at %s, first at %s", got.ApprovedBy, got.ApprovedAt, first)
	}
	f.mustMove(f.robot, tk, Backlog, nil)
	f.setting("policy_agents_approve_ready", "true")
	if got := f.mustMove(f.robot, tk, Ready, nil); got.ApprovedBy != "robot" {
		t.Errorf("approved by %q with the policy on, want robot", got.ApprovedBy)
	}
}

func TestReorderingInReadyIsNotAnApproval(t *testing.T) {
	f := newFixture(t)
	a := f.mustCreate(f.alice, Fields{Title: "A", Column: "ready"})
	b := f.mustCreate(f.alice, Fields{Title: "B", Column: "ready"})
	got := f.mustMove(f.robot, b, Ready, &Position{Before: a.Ref})
	if got.ApprovedBy != "alice" || !got.ApprovedAt.Equal(b.ApprovedAt) {
		t.Errorf("approval after a reorder = %s at %s", got.ApprovedBy, got.ApprovedAt)
	}
	f.wantOrder(Ready, 2, 1)
}

func TestMoveIntoInProgressIsRefused(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work", Column: "ready"})
	_, err := f.move(f.alice, tk, InProgress, nil)
	wantField(t, err, contract.InvalidInput, FieldTo)
	if !strings.Contains(err.Error(), "use claim") {
		t.Errorf("error = %v, want it to say use claim", err)
	}
	f.exec(`UPDATE ticket SET stage = 'in_progress' WHERE id = ?`, tk.ID)
	if got := f.mustMove(f.alice, tk, InProgress, &Position{Top: true}); got.Column != InProgress {
		t.Errorf("reorder in In Progress: column %s", got.Column)
	}
}

func TestDoneSetsAndClearsTheTimestamps(t *testing.T) {
	f := newFixture(t)
	for _, from := range []Column{Backlog, Ready, InProgress, Review} {
		t.Run(string(from), func(t *testing.T) {
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			f.exec(`UPDATE ticket SET stage = ? WHERE id = ?`, string(from), tk.ID)
			f.itime = 5000
			done := f.mustMove(f.alice, tk, Done, nil)
			at, itime := f.doneTimes(tk)
			if done.Column != Done || !at.Valid || at.Int64 != done.UpdatedAt.UnixMilli() || !done.DoneAt.Equal(done.UpdatedAt) {
				t.Fatalf("done_at = %v (shown %s), moved at %s", at, done.DoneAt, done.UpdatedAt)
			}
			if !itime.Valid || itime.Int64 != 5000 {
				t.Fatalf("done_itime = %v, want 5000", itime)
			}
			f.itime = 9000
			f.mustMove(f.alice, tk, Done, &Position{Top: true})
			if at2, itime2 := f.doneTimes(tk); at2 != at || itime2 != itime {
				t.Fatalf("a reorder in Done changed the times to %v / %v", at2, itime2)
			}
			back := f.mustMove(f.alice, tk, Backlog, nil)
			at, itime = f.doneTimes(tk)
			if at.Valid || itime.Valid || !back.DoneAt.IsZero() {
				t.Fatalf("after leaving Done: done_at %v, done_itime %v", at, itime)
			}
		})
	}
}

func TestMoveReadsTheInstanceClockOutsideTheTransaction(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	calls := 0
	f.svc.itime = func() int64 {
		calls++
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := f.st.WriteTx(ctx, func(*store.Queries) error { return nil }); err != nil {
			t.Errorf("the writer is held while the instance clock is read: %v", err)
		}
		return 1
	}
	f.mustMove(f.alice, tk, Done, nil)
	if calls == 0 {
		t.Error("the instance clock was not read")
	}
}

func TestMovePlacesTheTicket(t *testing.T) {
	cases := []struct {
		name     string
		position *Position
		want     []int64
	}{
		{"before the first", &Position{Before: "GJ-1"}, []int64{4, 1, 2, 3}},
		{"before a middle one", &Position{Before: "gj-3"}, []int64{1, 2, 4, 3}},
		{"after a middle one", &Position{After: "GJ-1"}, []int64{1, 4, 2, 3}},
		{"after the last", &Position{After: "GJ-3"}, []int64{1, 2, 3, 4}},
		{"top", &Position{Top: true}, []int64{4, 1, 2, 3}},
		{"bottom", &Position{Bottom: true}, []int64{1, 2, 3, 4}},
		{"no position", nil, []int64{1, 2, 3, 4}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			tks := f.mustCreateMany("A", "B", "C", "D")
			for _, tk := range tks[:3] {
				f.mustMove(f.alice, tk, Ready, nil)
			}
			before := f.count(`SELECT COUNT(*) FROM ticket WHERE revision = 2`)
			f.mustMove(f.alice, tks[3], Ready, c.position)
			f.wantOrder(Ready, c.want...)
			if n := f.count(`SELECT COUNT(*) FROM ticket WHERE revision = 2`); n != before+1 {
				t.Errorf("tickets changed by the move = %d, want 1", n-before)
			}
		})
	}
}

func TestReorderWithinAColumn(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B", "C")
	got := f.mustMove(f.robot, tks[2], Backlog, &Position{Before: "GJ-2"})
	f.wantOrder(Backlog, 1, 3, 2)
	field, oldValue, newValue := f.lastActivity(tks[2], ActionMove)
	if field != FieldRank || oldValue != `"`+tks[2].Rank+`"` || newValue != `"`+got.Rank+`"` {
		t.Errorf("reorder activity = %s %s -> %s", field, oldValue, newValue)
	}
	f.mustMove(f.robot, tks[0], Backlog, &Position{Bottom: true})
	f.wantOrder(Backlog, 3, 2, 1)
	f.mustMove(f.robot, tks[1], Backlog, &Position{Top: true})
	f.wantOrder(Backlog, 2, 3, 1)
	f.mustMove(f.robot, tks[1], Backlog, &Position{After: "GJ-1"})
	f.wantOrder(Backlog, 3, 1, 2)
}

func TestMoveWithoutChangeWritesNothing(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B", "C")
	events := f.count(`SELECT COUNT(*) FROM board_event`)
	for _, position := range []*Position{nil, {Before: "GJ-3"}, {After: "GJ-1"}} {
		if got := f.mustMove(f.alice, tks[1], Backlog, position); got.Revision != 1 || got.Rank != tks[1].Rank {
			t.Errorf("position %+v: revision %d, rank %s", position, got.Revision, got.Rank)
		}
	}
	f.mustMove(f.alice, tks[0], Backlog, &Position{Top: true})
	f.mustMove(f.alice, tks[2], Backlog, &Position{Bottom: true})
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != events {
		t.Errorf("board events = %d, want %d", n, events)
	}
}

func TestColumnOrderIsPriorityThenRankThenAge(t *testing.T) {
	f := newFixture(t)
	for _, priority := range []string{"low", "medium", "urgent", "medium", "high", "medium"} {
		f.mustCreate(f.alice, Fields{Title: priority, Priority: priority})
	}
	f.wantOrder(Backlog, 3, 5, 2, 4, 6, 1)
	f.mustMove(f.alice, Ticket{Ref: "GJ-6"}, Backlog, &Position{Top: true})
	f.wantOrder(Backlog, 3, 5, 6, 2, 4, 1)
	f.exec(`UPDATE ticket SET "rank" = 'a0', created_at = 100 - number WHERE priority = 2`)
	f.wantOrder(Backlog, 3, 5, 6, 4, 2, 1)
	f.exec(`UPDATE ticket SET closed = 1 WHERE number = 5`)
	f.wantOrder(Backlog, 3, 6, 4, 2, 1)
}

func TestMoveRefusals(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B", "C")
	f.mustCreate(f.alice, Fields{Title: "D", Column: "ready"})
	f.exec(`UPDATE ticket SET closed = 1 WHERE id = ?`, tks[2].ID)
	cases := []struct {
		name     string
		to       string
		position *Position
		field    string
	}{
		{"unknown column", "archive", nil, FieldTo},
		{"no column", "", nil, FieldTo},
		{"empty position", "backlog", &Position{}, FieldPosition},
		{"two places", "backlog", &Position{Top: true, Bottom: true}, FieldPosition},
		{"before and after", "backlog", &Position{Before: "GJ-1", After: "GJ-1"}, FieldPosition},
		{"bad anchor", "backlog", &Position{Before: "nope"}, FieldPosition},
		{"itself", "backlog", &Position{After: "gj-2"}, FieldPosition},
		{"anchor in another column", "backlog", &Position{After: "GJ-4"}, FieldPosition},
		{"closed anchor", "backlog", &Position{After: "GJ-3"}, FieldPosition},
		{"unknown anchor", "backlog", &Position{After: "GJ-99"}, FieldPosition},
		{"anchor on another board", "backlog", &Position{After: "ZZ-1"}, FieldPosition},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.move(f.alice, tks[1], Column(c.to), c.position)
			wantField(t, err, contract.InvalidInput, c.field)
		})
	}
	_, err := f.move(f.alice, tks[2], Ready, nil)
	wantCode(t, err, contract.Conflict)
	_, err = f.move(f.other, tks[1], Done, nil)
	wantCode(t, err, contract.NotFound)
	_, err = f.move(f.alice, Ticket{Ref: "GJ-99"}, Done, nil)
	wantCode(t, err, contract.NotFound)
	_, err = f.move(auth.Principal{}, tks[1], Done, nil)
	wantCode(t, err, contract.IdentityNotResolved)
	f.wantOrder(Backlog, 1, 2)
}

func TestHeldTicketIsMovedByItsHolderOrAHuman(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.exec(`UPDATE ticket SET stage = 'in_progress' WHERE id = ?`, tk.ID)
	f.claim(tk, f.robot, "claim")
	_, err := f.move(f.triage, tk, Backlog, nil)
	wantCode(t, err, contract.Forbidden)
	if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
		t.Errorf("holder = %q, want robot", d.Holder)
	}
	f.mustMove(f.robot, tk, Review, nil)
	f.mustMove(f.alice, tk, Backlog, nil)
}

func TestReviewToDoneIsAllowedUnderEveryReviewModel(t *testing.T) {
	for _, model := range []string{"human", "agent", "mixed"} {
		t.Run(model, func(t *testing.T) {
			f := newFixture(t)
			f.setting("review_model", `"`+model+`"`)
			held := func() Ticket {
				tk := f.createIn(Review, "Held")
				f.exec(`UPDATE ticket SET author_id = ? WHERE id = ?`, f.triage.AccountID, tk.ID)
				f.claim(tk, f.triage, "review_hold")
				return tk
			}
			reviewed := func() Ticket {
				tk := held()
				f.exec(`INSERT INTO agent_session (id, public_id, account_id, ticket_id, kind, started_at) VALUES (?, ?, ?, ?, 'review', 1)`, tk.ID, tk.Ref, f.robot.AccountID, tk.ID)
				f.exec(`INSERT INTO review_claim (ticket_id, board_id, account_id, agent_session_id, epoch, claimed_at, last_seen_itime) VALUES (?, ?, ?, ?, 1, 5, 5)`, tk.ID, f.board, f.robot.AccountID, tk.ID)
				return tk
			}
			authored := f.createIn(Review, "Written by the mover")
			f.exec(`UPDATE ticket SET author_id = ? WHERE id = ?`, f.robot.AccountID, authored.ID)
			for _, c := range []struct {
				name  string
				mover auth.Principal
				tk    Ticket
			}{
				{"an agent, unheld", f.robot, f.createIn(Review, "Unheld")},
				{"its agent author, unheld", f.robot, authored},
				{"the holder", f.triage, held()},
				{"the holder, with a reviewer", f.triage, reviewed()},
				{"the reviewer", f.robot, reviewed()},
				{"a human, held", f.alice, reviewed()},
			} {
				got, err := f.move(c.mover, c.tk, Done, nil)
				if err != nil || got.Column != Done || got.DoneAt.IsZero() {
					t.Errorf("%s: moved to %q, done at %s, %v", c.name, got.Column, got.DoneAt, err)
				}
			}
			tk := held()
			_, err := f.move(f.robot, tk, Done, nil)
			wantCode(t, err, contract.Forbidden)
			if n := f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND stage = 'review' AND done_at IS NULL`, tk.ID); n != 1 {
				t.Error("a refused move changed the ticket")
			}
		})
	}
}

func TestLeavingReviewClearsTheAgentApproval(t *testing.T) {
	for _, to := range []Column{Backlog, Ready, Done} {
		t.Run(string(to), func(t *testing.T) {
			f := newFixture(t)
			tks := f.mustCreateMany("A", "B")
			f.exec(`UPDATE ticket SET stage = 'review', agent_approved_at = 77, agent_approved_by = ?`, f.robot.AccountID)
			approved := func() int64 {
				t.Helper()
				return f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND agent_approved_at = 77 AND agent_approved_by = ?`, tks[1].ID, f.robot.AccountID)
			}
			got := f.mustMove(f.alice, tks[1], Review, &Position{Top: true})
			if got.Revision != 2 || approved() != 1 {
				t.Fatalf("after a reorder in Review: revision %d, approvals kept %d", got.Revision, approved())
			}
			f.mustMove(f.alice, tks[1], to, nil)
			if n := f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND agent_approved_at IS NULL AND agent_approved_by IS NULL`, tks[1].ID); n != 1 {
				t.Errorf("the agent approval was kept on moving to %s", to)
			}
		})
	}
}

func TestDoneRecountsTheTicketsItBlocks(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Blocker", "Other blocker", "Blocked")
	for _, blocker := range tks[:2] {
		f.exec(`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (?, ?, ?, 1)`, tks[2].ID, blocker.ID, f.board)
	}
	f.exec(`UPDATE ticket SET unfinished_blockers = 2 WHERE id = ?`, tks[2].ID)
	want := func(n int64) {
		t.Helper()
		if got := f.count(`SELECT unfinished_blockers FROM ticket WHERE id = ?`, tks[2].ID); got != n {
			t.Fatalf("unfinished blockers = %d, want %d", got, n)
		}
	}
	f.mustMove(f.alice, tks[0], Done, nil)
	want(1)
	f.mustMove(f.alice, tks[1], Done, nil)
	want(0)
	f.mustMove(f.alice, tks[0], Backlog, nil)
	want(1)
}

func TestLeaveHooksRunInTheMoveTransaction(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B")
	var left []Leave
	var refuse error
	f.svc.OnLeave(func(w *write.W, l Leave) error {
		left = append(left, l)
		if _, err := w.BumpRevision(l.TicketID); err != nil {
			return err
		}
		return refuse
	})
	f.mustMove(f.alice, tks[1], Backlog, &Position{Top: true})
	if len(left) != 0 {
		t.Fatalf("a reorder ran the leave hooks: %+v", left)
	}
	got := f.mustMove(f.alice, tks[0], Ready, nil)
	want := Leave{BoardID: f.board, TicketID: tks[0].ID, Ref: "GJ-1", From: Backlog, To: Ready}
	if len(left) != 1 || left[0] != want || got.Revision != 3 {
		t.Fatalf("hook calls = %+v, revision %d; want %+v and 3", left, got.Revision, want)
	}
	refuse = errors.New("hook refused")
	if _, err := f.move(f.alice, tks[0], Done, nil); !errors.Is(err, refuse) {
		t.Fatalf("error = %v, want the hook's", err)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND stage = 'ready' AND revision = 3 AND done_at IS NULL`, tks[0].ID); n != 1 {
		t.Error("a refused move was not rolled back")
	}
}

func TestKeyedMoveRetryReplaysTheResult(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	a := f.actor(f.alice)
	a.Meta.RequestKey, a.Meta.RequestHash = "move-1", write.RequestHash("POST", "/move", nil)
	first, err := f.svc.Move(context.Background(), a, tk.Ref, "done", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.mustMove(f.alice, tk, Backlog, nil)
	again, err := f.svc.Move(context.Background(), a, tk.Ref, "done", nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Column != Done || again.Revision != first.Revision {
		t.Errorf("replayed %s at revision %d, want done at %d", again.Column, again.Revision, first.Revision)
	}
	f.wantOrder(Backlog, 1)
}
