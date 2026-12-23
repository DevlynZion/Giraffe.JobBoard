package ticket

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const threeDays = int64(3 * 24 * time.Hour / time.Millisecond)

func (f *fixture) autoClose(now int64) bool {
	f.t.Helper()
	more, err := f.svc.AutoClose(context.Background(), now)
	if err != nil {
		f.t.Fatalf("AutoClose(%d): %v", now, err)
	}
	return more
}

func (f *fixture) doneOn(board int64, title string, doneItime int64) Ticket {
	f.t.Helper()
	tk := f.mustCreate(f.alice, Fields{Title: title})
	number := f.count(`SELECT COALESCE(MAX(number), 0) + 1 FROM ticket WHERE board_id = ?`, board)
	if board == f.board {
		number = tk.Number
	}
	f.exec(`UPDATE ticket SET stage = 'done', done_at = 1, done_itime = ?, board_id = ?, number = ? WHERE id = ?`, doneItime, board, number, tk.ID)
	return tk
}

func (f *fixture) wantClosed(tk Ticket, want bool) {
	f.t.Helper()
	if got := f.count(`SELECT closed FROM ticket WHERE id = ?`, tk.ID) == 1; got != want {
		f.t.Errorf("%s (%s) closed = %v, want %v", tk.Ref, tk.Title, got, want)
	}
}

func TestAutoCloseAfterThreeDaysInDoneNotBefore(t *testing.T) {
	f := newFixture(t)
	f.itime = 7000
	tk := f.mustCreate(f.alice, Fields{Title: "Shipped"})
	waits := f.mustCreate(f.alice, Fields{Title: "Waits"})
	if _, err := f.svc.AddDependency(context.Background(), f.actor(f.alice), waits.Ref, tk.Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Move(context.Background(), f.actor(f.alice), tk.Ref, string(Done), nil); err != nil {
		t.Fatal(err)
	}
	review := f.createIn(Review, "In review")
	before := f.count(`SELECT COUNT(*) FROM board_event`)

	f.autoClose(7000 + threeDays - 1)
	f.wantClosed(tk, false)
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != before {
		t.Errorf("board events = %d, want %d: nothing was due", n, before)
	}

	if f.autoClose(7000 + threeDays) {
		t.Error("one closed ticket reported more work")
	}
	got, err := f.svc.Show(context.Background(), f.alice.AccountID, tk.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Closed || got.Column != Done || got.CloseReason != "auto-closed" || got.ClosedBy != "" || got.UpdatedBy != "" || got.ClosedAt.IsZero() {
		t.Errorf("auto-closed ticket = %+v", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = 'ticket.close' AND actor_id IS NULL AND interface = 'system' AND new_value = '"auto-closed"'`, tk.ID); n != 1 {
		t.Errorf("system ticket.close entries = %d, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE entity_id = ? AND json_extract(change, '$.closed') = 1 AND json_extract(change, '$.close_reason') = 'auto-closed'`, tk.ID); n != 1 {
		t.Errorf("close events = %d, want 1", n)
	}
	if n := f.count(`SELECT unfinished_blockers FROM ticket WHERE id = ?`, waits.ID); n != 0 {
		t.Errorf("unfinished blockers of the waiting ticket = %d, want 0", n)
	}
	f.wantClosed(review, false)
	f.wantClosed(waits, false)

	after := f.count(`SELECT COUNT(*) FROM activity`)
	f.autoClose(7000 + 2*threeDays)
	if n := f.count(`SELECT COUNT(*) FROM activity`); n != after {
		t.Errorf("a second run wrote %d activity entries", n-after)
	}
}

func TestAutoCloseFollowsTheBoardOverrideAndZeroMeansNever(t *testing.T) {
	f := newFixture(t)
	quick, never := f.addBoard("QK", "main"), f.addBoard("NV", "main")
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, 'auto_close_after_ms', '1000', 1), (?, 'auto_close_after_ms', '0', 1)`, quick, never)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('auto_close_after_ms', '5000', 1)`)
	onQuick, onNever, onDefault := f.doneOn(quick, "Quick", 100), f.doneOn(never, "Never", 100), f.doneOn(f.board, "Instance", 100)

	f.autoClose(1099)
	f.wantClosed(onQuick, false)
	f.autoClose(1100)
	f.wantClosed(onQuick, true)
	f.wantClosed(onDefault, false)
	f.autoClose(5100)
	f.wantClosed(onDefault, true)
	f.autoClose(100 * threeDays)
	f.wantClosed(onNever, false)

	f.exec(`UPDATE instance_setting SET value = '0'`)
	later := f.doneOn(f.board, "Instance never", 100)
	f.autoClose(100 * threeDays)
	f.wantClosed(later, false)
}

func TestAutoCloseDoesNothingDuringGraceOrMaintenance(t *testing.T) {
	f := newFixture(t)
	tk := f.doneOn(f.board, "Old", 0)
	f.exec(`UPDATE instance SET grace_until_itime = ?`, threeDays+10)
	f.autoClose(threeDays + 9)
	f.wantClosed(tk, false)
	f.exec(`UPDATE instance SET maintenance = 1`)
	f.autoClose(threeDays + 10)
	f.wantClosed(tk, false)
	f.exec(`UPDATE instance SET maintenance = 0`)
	f.autoClose(threeDays + 10)
	f.wantClosed(tk, true)
}

func TestAutoCloseWorksInBatchesOfAHundredOldestFirst(t *testing.T) {
	f := newFixture(t)
	var all []Ticket
	for i := range AutoCloseBatch + 1 {
		all = append(all, f.doneOn(f.board, fmt.Sprintf("Ticket %d", i), int64(1000-i)))
	}
	if !f.autoClose(threeDays + 1000) {
		t.Error("a full batch did not report more work")
	}
	f.wantClosed(all[0], false)
	if n := f.count(`SELECT COUNT(*) FROM ticket WHERE closed = 1`); n != AutoCloseBatch {
		t.Errorf("closed = %d, want %d", n, AutoCloseBatch)
	}
	if f.autoClose(threeDays + 1000) {
		t.Error("the last batch reported more work")
	}
	f.wantClosed(all[0], true)
}

func TestAutoCloseOfOneTicketDoesNotUndoOrStopTheOthers(t *testing.T) {
	f := newFixture(t)
	first, bad, last := f.doneOn(f.board, "First", 1), f.doneOn(f.board, "Bad", 2), f.doneOn(f.board, "Last", 3)
	down := errors.New("hook down")
	f.svc.OnLeave(func(_ *write.W, l Leave) error {
		if l.TicketID == bad.ID {
			return down
		}
		return nil
	})
	if _, err := f.svc.AutoClose(context.Background(), threeDays+3); !errors.Is(err, down) {
		t.Errorf("AutoClose error = %v, want the failure of the bad ticket", err)
	}
	f.wantClosed(first, true)
	f.wantClosed(bad, false)
	f.wantClosed(last, true)
}

func TestReopeningIntoDoneStartsTheAutoClosePeriodAgain(t *testing.T) {
	f := newFixture(t)
	tk := f.doneOn(f.board, "Again", 0)
	f.autoClose(threeDays)
	f.itime = threeDays + 50
	f.mustReopen(f.alice, tk, Done)
	f.autoClose(2*threeDays + 49)
	f.wantClosed(tk, false)
	f.autoClose(2*threeDays + 50)
	f.wantClosed(tk, true)
}
