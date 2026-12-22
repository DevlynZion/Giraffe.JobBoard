package ticket

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var allColumns = []Column{Backlog, Ready, InProgress, Review, Done}

func (f *fixture) close(p auth.Principal, tk Ticket, reason string) (Ticket, error) {
	f.t.Helper()
	return f.svc.Close(context.Background(), f.actor(p), tk.Ref, Closing{Reason: reason})
}

func (f *fixture) mustClose(p auth.Principal, tk Ticket, reason string) Ticket {
	f.t.Helper()
	got, err := f.close(p, tk, reason)
	if err != nil {
		f.t.Fatalf("Close(%s, %q) as %s: %v", tk.Ref, reason, p.Name, err)
	}
	return got
}

func (f *fixture) reopen(p auth.Principal, tk Ticket, to Column) (Ticket, error) {
	f.t.Helper()
	return f.svc.Reopen(context.Background(), f.actor(p), tk.Ref, string(to))
}

func (f *fixture) mustReopen(p auth.Principal, tk Ticket, to Column) Ticket {
	f.t.Helper()
	got, err := f.reopen(p, tk, to)
	if err != nil {
		f.t.Fatalf("Reopen(%s, %q) as %s: %v", tk.Ref, to, p.Name, err)
	}
	return got
}

func (f *fixture) createIn(column Column, title string) Ticket {
	f.t.Helper()
	tk := f.mustCreate(f.alice, Fields{Title: title})
	f.exec(`UPDATE ticket SET stage = ? WHERE id = ?`, string(column), tk.ID)
	return tk
}

func TestCloseFromEachColumn(t *testing.T) {
	for _, column := range allColumns {
		t.Run(string(column), func(t *testing.T) {
			f := newFixture(t)
			tk := f.createIn(column, "Work")
			stays := f.createIn(column, "Other")
			events := f.count(`SELECT COUNT(*) FROM board_event`)
			got := f.mustClose(f.robot, tk, "  won't do ")
			if !got.Closed || got.Column != column || got.CloseReason != "won't do" || got.ClosedBy != "robot" || got.ClosedAt.IsZero() || !got.ClosedAt.Equal(got.UpdatedAt) || got.UpdatedBy != "robot" || got.Revision != 2 {
				t.Fatalf("closed = %+v", got)
			}
			f.wantOrder(column, stays.Number)
			field, oldValue, newValue := f.lastActivity(tk, ActionClose)
			if field != FieldCloseReason || oldValue != "" || newValue != `"won't do"` {
				t.Errorf("close activity = %s %s -> %s", field, oldValue, newValue)
			}
			if n := f.count(`SELECT COUNT(*) FROM board_event`); n != events+1 {
				t.Errorf("board events = %d, want %d", n, events+1)
			}
			if n := f.count(`SELECT COUNT(*) FROM board_event WHERE entity_id = ? AND json_extract(change, '$.closed') = 1 AND json_extract(change, '$.close_reason') = 'won''t do' AND json_extract(change, '$.revision') = 2`, tk.ID); n != 1 {
				t.Errorf("close events = %d, want 1", n)
			}
		})
	}
}

func TestCloseWithoutAReason(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustReopen(f.alice, f.mustClose(f.alice, tk, "duplicate"), "")
	if got := f.mustClose(f.alice, tk, " "); !got.Closed || got.CloseReason != "" {
		t.Errorf("closed = %v, reason %q", got.Closed, got.CloseReason)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket WHERE close_reason IS NULL`); n != 1 {
		t.Error("the reason of the earlier closure was kept")
	}
}

func TestCloseRefusals(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	_, err := f.close(f.alice, tk, strings.Repeat("x", 201))
	wantField(t, err, contract.TooLarge, FieldCloseReason)
	_, err = f.close(f.alice, tk, "two\nlines")
	wantField(t, err, contract.InvalidInput, FieldCloseReason)
	_, err = f.close(f.other, tk, "")
	wantCode(t, err, contract.NotFound)
	_, err = f.close(f.alice, Ticket{Ref: "GJ-99"}, "")
	wantCode(t, err, contract.NotFound)
	_, err = f.close(f.alice, Ticket{Ref: "nope"}, "")
	wantCode(t, err, contract.InvalidInput)
	_, err = f.close(auth.Principal{}, tk, "")
	wantCode(t, err, contract.IdentityNotResolved)
	secret := "ghp_" + strings.Repeat("aB3", 12)
	_, err = f.close(f.alice, tk, secret)
	wantField(t, err, contract.PossibleSecret, FieldCloseReason)
	f.wantOrder(Backlog, 1)
	got, err := f.svc.Close(context.Background(), f.actor(f.alice), tk.Ref, Closing{Reason: secret, ConfirmPossibleSecret: true})
	if err != nil || got.CloseReason != secret {
		t.Fatalf("confirmed reason = %q, %v", got.CloseReason, err)
	}
	_, err = f.close(f.alice, tk, "again")
	wantCode(t, err, contract.Conflict)
}

func TestHeldTicketIsClosedByItsHolderOrAHuman(t *testing.T) {
	for _, kind := range []string{"claim", "review_hold"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			for _, closer := range []auth.Principal{f.robot, f.alice} {
				tk := f.createIn(InProgress, "Work")
				f.claim(tk, f.robot, kind)
				_, err := f.close(f.triage, tk, "")
				wantCode(t, err, contract.Forbidden)
				if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
					t.Errorf("holder = %q, want robot", d.Holder)
				}
				f.mustClose(closer, tk, "")
			}
		})
	}
}

func TestCloseRunsTheLeaveHooks(t *testing.T) {
	f := newFixture(t)
	tk := f.createIn(InProgress, "Work")
	f.claim(tk, f.robot, "claim")
	var left []Leave
	var refuse error
	f.svc.OnLeave(func(_ *write.W, l Leave) error {
		left = append(left, l)
		return refuse
	})
	refuse = errors.New("hook refused")
	if _, err := f.close(f.alice, tk, ""); !errors.Is(err, refuse) {
		t.Fatalf("error = %v, want the hook's", err)
	}
	f.wantOrder(InProgress, 1)
	refuse = nil
	f.mustClose(f.alice, tk, "")
	want := Leave{BoardID: f.board, TicketID: tk.ID, Ref: "GJ-1", From: InProgress, To: InProgress, Closed: true}
	if len(left) != 2 || left[1] != want {
		t.Fatalf("hook calls = %+v, want %+v last", left, want)
	}
}

func TestCloseClearsTheAgentApproval(t *testing.T) {
	f := newFixture(t)
	tk := f.createIn(Review, "Work")
	f.exec(`UPDATE ticket SET agent_approved_at = 77, agent_approved_by = ?`, f.robot.AccountID)
	f.mustClose(f.alice, tk, "")
	if n := f.count(`SELECT COUNT(*) FROM ticket WHERE agent_approved_at IS NULL AND agent_approved_by IS NULL`); n != 1 {
		t.Error("the agent approval was kept")
	}
}

func TestReopenGoesToTheBottomOfBacklogByDefault(t *testing.T) {
	for _, column := range allColumns {
		t.Run(string(column), func(t *testing.T) {
			f := newFixture(t)
			tk := f.createIn(column, "Work")
			f.mustCreateMany("B", "C")
			closed := f.mustClose(f.alice, tk, "duplicate")
			got := f.mustReopen(f.robot, tk, "")
			if got.Closed || got.Column != Backlog || got.Revision != 3 || got.UpdatedBy != "robot" || !got.DoneAt.IsZero() {
				t.Fatalf("reopened = %+v", got)
			}
			if !got.ClosedAt.Equal(closed.ClosedAt) || got.ClosedBy != "alice" || got.CloseReason != "duplicate" {
				t.Errorf("the last closure = %s by %q, %q", got.ClosedAt, got.ClosedBy, got.CloseReason)
			}
			f.wantOrder(Backlog, 2, 3, 1)
			field, oldValue, newValue := f.lastActivity(tk, ActionReopen)
			if field != FieldColumn || oldValue != `"`+string(column)+`"` || newValue != `"backlog"` {
				t.Errorf("reopen activity = %s %s -> %s", field, oldValue, newValue)
			}
			if n := f.count(`SELECT COUNT(*) FROM board_event WHERE entity_id = ? AND json_extract(change, '$.closed') = 0 AND json_extract(change, '$.column') = 'backlog' AND json_extract(change, '$.rank') = ? AND json_extract(change, '$.revision') = 3`, tk.ID, got.Rank); n != 1 {
				t.Errorf("reopen events = %d, want 1", n)
			}
		})
	}
}

func TestReopenIntoReadyNeedsApprovalRights(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work", Column: "ready"})
	f.mustClose(f.robot, tk, "")
	_, err := f.reopen(f.robot, tk, Ready)
	wantCode(t, err, contract.Forbidden)
	f.wantOrder(Ready)
	got := f.mustReopen(f.triage, tk, Ready)
	if got.Column != Ready || got.ApprovedBy != "sorter" || !got.ApprovedAt.After(tk.ApprovedAt) {
		t.Fatalf("reopened by triage = %+v", got)
	}
	f.wantOrder(Ready, 1)
	f.mustClose(f.robot, tk, "")
	f.setting("policy_agents_approve_ready", "true")
	if got := f.mustReopen(f.robot, tk, Ready); got.ApprovedBy != "robot" {
		t.Errorf("approved by %q with the policy on, want robot", got.ApprovedBy)
	}
}

func TestReopenRefusals(t *testing.T) {
	f := newFixture(t)
	tk := f.createIn(InProgress, "Work")
	_, err := f.reopen(f.alice, tk, "")
	wantCode(t, err, contract.Conflict)
	f.mustClose(f.alice, tk, "")
	_, err = f.reopen(f.alice, tk, InProgress)
	wantField(t, err, contract.InvalidInput, FieldTo)
	if !strings.Contains(err.Error(), "use claim") {
		t.Errorf("error = %v, want it to say use claim", err)
	}
	_, err = f.reopen(f.alice, tk, "archive")
	wantField(t, err, contract.InvalidInput, FieldTo)
	_, err = f.reopen(f.other, tk, "")
	wantCode(t, err, contract.NotFound)
	_, err = f.reopen(auth.Principal{}, tk, "")
	wantCode(t, err, contract.IdentityNotResolved)
	if n := f.count(`SELECT COUNT(*) FROM ticket WHERE closed = 1 AND revision = 2`); n != 1 {
		t.Error("a refused reopen changed the ticket")
	}
}

func TestReopenIntoDoneStartsTheDoneTimesAnew(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	first := f.mustMove(f.alice, tk, Done, nil)
	closed := f.mustClose(f.alice, tk, "")
	if !closed.DoneAt.Equal(first.DoneAt) {
		t.Errorf("closing changed done_at from %s to %s", first.DoneAt, closed.DoneAt)
	}
	f.itime = 9000
	got := f.mustReopen(f.alice, tk, Done)
	at, itime := f.doneTimes(tk)
	if got.Column != Done || !got.DoneAt.After(first.DoneAt) || at.Int64 != got.UpdatedAt.UnixMilli() || itime.Int64 != 9000 {
		t.Errorf("reopened into %s, done_at %v, done_itime %v", got.Column, at, itime)
	}
	f.mustClose(f.alice, tk, "")
	f.mustReopen(f.alice, tk, Backlog)
	if at, itime := f.doneTimes(tk); at.Valid || itime.Valid {
		t.Errorf("after reopening into Backlog: done_at %v, done_itime %v", at, itime)
	}
}

func TestReopenFromReviewIntoDoneFollowsTheReviewModel(t *testing.T) {
	f := newFixture(t)
	tk := f.createIn(Review, "Work")
	f.mustClose(f.robot, tk, "")
	_, err := f.reopen(f.robot, tk, Done)
	wantCode(t, err, contract.ReviewNotEnabled)
	f.mustReopen(f.alice, tk, Done)
}

func TestCloseAndReopenRecountTheTicketsItBlocks(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("Blocker", "Blocked")
	f.exec(`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (?, ?, ?, 1)`, tks[1].ID, tks[0].ID, f.board)
	f.exec(`UPDATE ticket SET unfinished_blockers = 1 WHERE id = ?`, tks[1].ID)
	want := func(n int64) {
		t.Helper()
		if got := f.count(`SELECT unfinished_blockers FROM ticket WHERE id = ?`, tks[1].ID); got != n {
			t.Fatalf("unfinished blockers = %d, want %d", got, n)
		}
	}
	f.mustClose(f.alice, tks[0], "")
	want(0)
	f.mustReopen(f.alice, tks[0], "")
	want(1)
	f.mustClose(f.alice, tks[0], "")
	f.mustReopen(f.alice, tks[0], Done)
	want(0)
}

func TestKeyedCloseRetryReplaysTheResult(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	a := f.actor(f.alice)
	a.Meta.RequestKey, a.Meta.RequestHash = "close-1", write.RequestHash("POST", "/close", nil)
	for range 2 {
		got, err := f.svc.Close(context.Background(), a, tk.Ref, Closing{})
		if err != nil || !got.Closed || got.Revision != 2 {
			t.Fatalf("close = revision %d, closed %v, %v", got.Revision, got.Closed, err)
		}
	}
}

func (f *fixture) archive(page Page) ArchivePage {
	f.t.Helper()
	got, err := f.svc.ArchiveList(context.Background(), f.alice.AccountID, " gj ", Filter{}, page)
	if err != nil {
		f.t.Fatalf("ArchiveList(%+v): %v", page, err)
	}
	return got
}

func numbers(p ArchivePage) []int64 {
	out := make([]int64, len(p.Tickets))
	for i, t := range p.Tickets {
		out[i] = t.Number
	}
	return out
}

func TestArchiveListsClosedTicketsNewestFirst(t *testing.T) {
	f := newFixture(t)
	if got := f.archive(Page{}); got.Tickets == nil || len(got.Tickets) != 0 || got.NextCursor != "" {
		t.Fatalf("empty archive = %+v", got)
	}
	tks := f.mustCreateMany("A", "B", "C", "D", "E")
	f.mustMove(f.alice, tks[2], Done, nil)
	for _, i := range []int{1, 2, 0, 4} {
		f.mustClose(f.robot, tks[i], "duplicate")
	}
	f.mustReopen(f.alice, tks[0], "")
	f.exec(`INSERT INTO clearout (board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (?, 1, 0, 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET clearout_id = 1 WHERE id = ?`, tks[4].ID)
	otherBoard := f.addBoard("ZZ", "main")
	f.exec(`INSERT INTO ticket (board_id, number, title, "rank", closed, closed_at, created_at, updated_at) VALUES (?, 9, 'Elsewhere', 'a0', 1, 5, 1, 1)`, otherBoard)
	got := f.archive(Page{})
	if want := []int64{3, 2}; !slices.Equal(numbers(got), want) || got.NextCursor != "" {
		t.Fatalf("archive = %v, cursor %q, want %v", numbers(got), got.NextCursor, want)
	}
	first := got.Tickets[0]
	if first.Ref != "GJ-3" || first.Title != "C" || first.Column != Done || first.Priority != Medium || first.CloseReason != "duplicate" || first.ClosedBy != "robot" || first.ClosedAt.IsZero() || first.DoneAt.IsZero() {
		t.Errorf("archived = %+v", first)
	}
}

func TestArchivePagesByKeyset(t *testing.T) {
	f := newFixture(t)
	tks := f.mustCreateMany("A", "B", "C", "D", "E", "F")
	for _, tk := range tks[:5] {
		f.mustClose(f.alice, tk, "")
	}
	f.exec(`UPDATE ticket SET closed_at = 1000 WHERE number IN (2, 3, 4)`)
	f.exec(`UPDATE ticket SET closed_at = 900 WHERE number = 1`)
	page := f.archive(Page{Limit: 2})
	got := numbers(page)
	f.mustClose(f.alice, tks[5], "")
	for page.NextCursor != "" {
		page = f.archive(Page{Limit: 2, Cursor: page.NextCursor})
		got = append(got, numbers(page)...)
	}
	if want := []int64{5, 4, 3, 2, 1}; !slices.Equal(got, want) {
		t.Errorf("pages = %v, want %v", got, want)
	}
	if page := f.archive(Page{Limit: 6}); len(page.Tickets) != 6 || page.NextCursor != "" {
		t.Errorf("a full last page = %d tickets, cursor %q", len(page.Tickets), page.NextCursor)
	}
}

func TestArchiveDefaultLimit(t *testing.T) {
	f := newFixture(t)
	for range DefaultPageLimit + 1 {
		f.mustCreate(f.alice, Fields{Title: "T"})
	}
	f.exec(`UPDATE ticket SET closed = 1, closed_at = 1000 + number`)
	if page := f.archive(Page{}); len(page.Tickets) != DefaultPageLimit || page.NextCursor == "" {
		t.Errorf("default page = %d tickets, cursor %q", len(page.Tickets), page.NextCursor)
	}
}

func TestArchiveRefusals(t *testing.T) {
	f := newFixture(t)
	list := func(account int64, key string, page Page) error {
		_, err := f.svc.ArchiveList(context.Background(), account, key, Filter{}, page)
		return err
	}
	for _, limit := range []int{-1, MaxPageLimit + 1} {
		wantField(t, list(f.alice.AccountID, "GJ", Page{Limit: limit}), contract.InvalidInput, FieldLimit)
	}
	for _, cursor := range []string{"!", "MTIz", "YS5i", "MS4w", "MC4x"} {
		wantField(t, list(f.alice.AccountID, "GJ", Page{Cursor: cursor}), contract.InvalidInput, FieldCursor)
	}
	wantCode(t, list(f.other.AccountID, "GJ", Page{}), contract.NotFound)
	wantCode(t, list(f.alice.AccountID, "ZZ", Page{}), contract.NotFound)
	wantCode(t, list(0, "GJ", Page{}), contract.IdentityNotResolved)
}
