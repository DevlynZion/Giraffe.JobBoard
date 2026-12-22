package claim

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const defaultTimeout = int64(30 * time.Minute / time.Millisecond)

type staleFixture struct {
	*fixture
	releaser *StaleReleaser
	events   []write.Event
}

func newStaleFixture(t *testing.T) *staleFixture {
	t.Helper()
	f := &staleFixture{fixture: newFixture(t)}
	pipeline := write.New(f.st, func() time.Time { return start })
	pipeline.AfterCommit(func(events []write.Event) { f.events = append(f.events, events...) })
	f.releaser = NewStaleReleaser(f.st, pipeline)
	return f
}

func (f *staleFixture) run(now int64) bool {
	f.t.Helper()
	more, err := f.releaser.Run(context.Background(), now)
	if err != nil {
		f.t.Fatalf("Run(%d): %v", now, err)
	}
	return more
}

func (f *staleFixture) wantHeld(tk ticket.Ticket, column ticket.Column) {
	f.t.Helper()
	got := f.show(tk)
	if got.Claim == nil || got.Column != column || got.Attention {
		f.t.Errorf("%s = column %s, claim %+v, attention %v; want its claim untouched in %s", tk.Ref, got.Column, got.Claim, got.Attention, column)
	}
}

func (f *staleFixture) wantStale(tk ticket.Ticket) ticket.Ticket {
	f.t.Helper()
	got := f.show(tk)
	if got.Claim != nil || got.Column != ticket.Ready || !got.Attention {
		f.t.Errorf("%s = column %s, claim %+v, attention %v; want it back in ready with the attention flag", tk.Ref, got.Column, got.Claim, got.Attention)
	}
	return got
}

func TestSilentClaimGoesStaleAfterTheTimeoutNotBefore(t *testing.T) {
	f := newStaleFixture(t)
	waiting := f.create(ticket.Ready, "Waiting")
	tk := f.create(ticket.Ready, "Crashed")
	c := f.mustClaim(f.robot, tk, Options{Branch: "feat/crashed"})
	before := f.show(tk)

	if f.run(f.itime + defaultTimeout) {
		t.Error("an empty batch reports more work")
	}
	f.wantHeld(tk, ticket.InProgress)

	f.run(f.itime + defaultTimeout + 1)
	got := f.wantStale(tk)
	reason := "Previous claim by robot went stale after 30 min of no heartbeat"
	if got.AttentionReason != reason {
		t.Errorf("attention reason = %q, want %q", got.AttentionReason, reason)
	}
	if got.Revision != before.Revision+1 || got.UpdatedBy != "" || got.Branch != "feat/crashed" {
		t.Errorf("ticket = revision %d, updated by %q, branch %q; want one revision more, the system and the branch kept", got.Revision, got.UpdatedBy, got.Branch)
	}
	if got.ApprovedBy != before.ApprovedBy || !got.ApprovedAt.Equal(before.ApprovedAt) || got.ApprovedBy == "" {
		t.Errorf("approval = %q at %v, want it kept from %q at %v", got.ApprovedBy, got.ApprovedAt, before.ApprovedBy, before.ApprovedAt)
	}
	if got.Rank <= f.show(waiting).Rank {
		t.Error("the ticket is not at the bottom of ready")
	}
	f.wantEnded(c.SessionID, EndStale)
}

func TestStaleReleaseIsRecordedByTheSystem(t *testing.T) {
	f := newStaleFixture(t)
	epic := f.exec(`INSERT INTO epic (board_id, number, title, created_at, created_by, updated_at) VALUES (?, 1, 'Epic', 1, ?, 1)`, f.board, f.alice.AccountID)
	tk := f.create(ticket.Ready, "Crashed")
	f.exec(`UPDATE ticket SET epic_id = ? WHERE id = ?`, epic, tk.ID)
	f.mustClaim(f.robot, tk, Options{})
	recorded := f.count(`SELECT COUNT(*) FROM activity`)
	f.run(f.itime + defaultTimeout + 1)

	if n := f.count(`SELECT COUNT(*) FROM activity`) - recorded; n != 1 {
		t.Errorf("a stale release wrote %d activity entries, want 1", n)
	}
	var actor sql.NullInt64
	var iface, action, field, oldValue, newValue, message string
	f.scan(`SELECT actor_id, interface, action, field, old_value, new_value, message FROM activity WHERE ticket_id = ? ORDER BY id DESC LIMIT 1`, []any{tk.ID}, &actor, &iface, &action, &field, &oldValue, &newValue, &message)
	if actor.Valid || iface != "system" || action != "claim.stale" || field != "column" || oldValue != `"in_progress"` || newValue != `"ready"` {
		t.Errorf("activity = actor %v, %s %s %s %s -> %s", actor, iface, action, field, oldValue, newValue)
	}
	if message != "Previous claim by robot went stale after 30 min of no heartbeat" {
		t.Errorf("activity message = %q", message)
	}
	moved := f.lastEvent("ticket", tk)
	if moved["column"] != "ready" || moved["attention"] != true || moved["attention_reason"] != message || moved["epic_id"] != float64(epic) {
		t.Errorf("ticket event = %v", moved)
	}
	ended := f.lastEvent("claim", tk)
	if value, ok := ended["claim"]; !ok || value != nil || ended["epic_id"] != float64(epic) || ended["ticket_id"] != float64(tk.ID) {
		t.Errorf("claim event = %v", ended)
	}
	if len(f.events) != 2 {
		t.Errorf("published %d events after the commit, want 2, so that waiting agents wake", len(f.events))
	}
}

func TestStaleTimeoutFollowsTheBoardThenTheInstance(t *testing.T) {
	f := newStaleFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('stale_timeout_ms', '1200000', 1)`)
	tk := f.create(ticket.Ready, "Instance timeout")
	f.mustClaim(f.robot, tk, Options{})
	f.run(f.itime + 1200000)
	f.wantHeld(tk, ticket.InProgress)

	f.setting("stale_timeout_ms", "2400000")
	f.run(f.itime + 2400000)
	f.wantHeld(tk, ticket.InProgress)

	f.exec(`UPDATE board_setting SET value = '600000' WHERE key = 'stale_timeout_ms'`)
	elsewhere := f.addBoard("OT", f.alice, f.robot)
	other := f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "OT", ticket.Fields{Title: "Other board", Column: "ready"}))
	f.mustClaim(f.robot, other, Options{})
	f.run(f.itime + 600001)
	f.wantStale(tk)
	f.wantHeld(other, ticket.InProgress)
	if other.BoardID != elsewhere {
		t.Fatalf("board = %d, want %d", other.BoardID, elsewhere)
	}
	f.run(f.itime + 1200001)
	f.wantStale(other)
}

func TestNothingGoesStaleDuringGraceOrMaintenance(t *testing.T) {
	f := newStaleFixture(t)
	tk := f.create(ticket.Ready, "Held")
	f.mustClaim(f.robot, tk, Options{})
	now := f.itime + 2*defaultTimeout

	f.exec(`UPDATE instance SET grace_until_itime = ?`, now+1)
	f.run(now)
	f.wantHeld(tk, ticket.InProgress)

	f.exec(`UPDATE instance SET maintenance = 1`)
	f.run(now + 1)
	f.wantHeld(tk, ticket.InProgress)

	f.exec(`UPDATE instance SET maintenance = 0`)
	f.run(now + 1)
	f.wantStale(tk)
}

func TestHumanClaimsAndReviewHoldsNeverGoStale(t *testing.T) {
	f := newStaleFixture(t)
	human := f.create(ticket.Ready, "Human")
	f.mustClaim(f.alice, human, Options{})
	moved := f.create(ticket.Ready, "Moved to review")
	f.mustClaim(f.robot, moved, Options{})
	f.move(f.robot, moved, ticket.Review)

	f.run(f.itime + 100*defaultTimeout)
	f.wantHeld(human, ticket.InProgress)
	f.wantHeld(moved, ticket.Review)
}

func TestAStaleReviewClaimEndsAndTheTicketStaysInReview(t *testing.T) {
	f := newStaleFixture(t)
	tk := f.create(ticket.Review, "Reviewed")
	session := f.reviewed(tk, f.robot, f.other)
	f.exec(`UPDATE review_claim SET last_seen_itime = ? WHERE ticket_id = ?`, f.itime, tk.ID)
	before := f.show(tk)
	f.run(f.itime + defaultTimeout)
	if f.show(tk).Reviewer == nil {
		t.Fatal("the review claim went stale too early")
	}

	f.exec(`UPDATE instance SET maintenance = 1`)
	f.run(f.itime + defaultTimeout + 1)
	if f.show(tk).Reviewer == nil {
		t.Fatal("the review claim went stale during maintenance")
	}
	f.exec(`UPDATE instance SET maintenance = 0`)

	f.run(f.itime + defaultTimeout + 1)
	f.wantHeld(tk, ticket.Review)
	f.wantEnded(session, EndStale)
	if got := f.show(tk); got.Reviewer != nil || got.Revision != before.Revision {
		t.Errorf("reviewer %+v, revision %d; want none and %d", got.Reviewer, got.Revision, before.Revision)
	}
	var actor sql.NullInt64
	var iface, message string
	f.scan(`SELECT actor_id, interface, message FROM activity WHERE ticket_id = ? AND action = 'review.stale'`, []any{tk.ID}, &actor, &iface, &message)
	if actor.Valid || iface != "system" || message != "The review claim of other went stale after 30 min of no heartbeat" {
		t.Errorf("activity = actor %v, %s, %q", actor, iface, message)
	}
	event := f.lastEvent("claim", tk)
	if value, ok := event["review_claim"]; !ok || value != nil {
		t.Errorf("claim event = %v", event)
	}
	if _, ok := event["claim"]; ok {
		t.Error("the event says the review hold ended")
	}
}

func TestAHeartbeatBeforeTheReleaseKeepsTheReviewClaim(t *testing.T) {
	f := newStaleFixture(t)
	tk := f.create(ticket.Review, "Reviewed")
	session := f.reviewed(tk, f.robot, f.other)
	now := f.itime + defaultTimeout + 1
	f.itime = now
	sessions := NewSessions(f.st, f.releaser.pipeline, func() int64 { return f.itime })
	if _, err := sessions.Heartbeat(context.Background(), f.other, session); err != nil {
		t.Fatal(err)
	}
	if err := f.releaser.releaseReview(context.Background(), tk.ID, now); err != nil {
		t.Fatal(err)
	}
	if f.show(tk).Reviewer == nil {
		t.Error("the review claim ended although a heartbeat came first")
	}
}

func TestReturnedClaimGoesStaleFromTheMomentItWasSentBack(t *testing.T) {
	f := newStaleFixture(t)
	tk := f.create(ticket.Ready, "Sent back")
	f.mustClaim(f.robot, tk, Options{})
	sentBack := f.itime + defaultTimeout
	f.exec(`UPDATE claim SET agent_session_id = NULL, last_seen_itime = ? WHERE ticket_id = ?`, sentBack, tk.ID)

	f.run(sentBack + defaultTimeout)
	f.wantHeld(tk, ticket.InProgress)
	f.run(sentBack + defaultTimeout + 1)
	f.wantStale(tk)
}

func TestHeartbeatBeforeTheReleaseKeepsTheClaim(t *testing.T) {
	f := newStaleFixture(t)
	tk := f.create(ticket.Ready, "Just in time")
	c := f.mustClaim(f.robot, tk, Options{})
	now := f.itime + defaultTimeout + 1
	f.itime = now
	sessions := NewSessions(f.st, f.releaser.pipeline, func() int64 { return f.itime })
	if _, err := sessions.Heartbeat(context.Background(), f.robot, c.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := f.releaser.release(context.Background(), tk.ID, now); err != nil {
		t.Fatal(err)
	}
	f.wantHeld(tk, ticket.InProgress)
}

func TestStaleTicketThatLostItsApprovalGoesToBacklog(t *testing.T) {
	f := newStaleFixture(t)
	tk := f.create(ticket.Ready, "Approved title")
	c := f.mustClaim(f.robot, tk, Options{})
	title := "Title nobody approved"
	f.must(f.tickets.Edit(context.Background(), f.actor(f.robot), tk.Ref, ticket.Patch{Title: &title}, c.Ticket.Revision))

	f.run(f.itime + defaultTimeout + 1)
	got := f.show(tk)
	if got.Column != ticket.Backlog || !got.Attention || got.Claim != nil {
		t.Errorf("ticket = column %s, attention %v, claim %+v; want backlog with the attention flag", got.Column, got.Attention, got.Claim)
	}
	var newValue string
	f.scan(`SELECT new_value FROM activity WHERE ticket_id = ? AND action = 'claim.stale'`, []any{tk.ID}, &newValue)
	if newValue != `"backlog"` {
		t.Errorf("activity new value = %s, want backlog", newValue)
	}
}

func TestSessionTellsWhyItsClaimWentAway(t *testing.T) {
	f := newStaleFixture(t)
	sessions := NewSessions(f.st, f.releaser.pipeline, func() int64 { return f.itime })
	crashed := f.create(ticket.Ready, "Crashed")
	c := f.mustClaim(f.robot, crashed, Options{})
	exited := f.create(ticket.Ready, "Exited")
	e := f.mustClaim(f.other, exited, Options{})
	if _, err := sessions.End(context.Background(), f.other, e.SessionID, EndSessionEnded); err != nil {
		t.Fatal(err)
	}

	f.run(f.itime + defaultTimeout + 1)
	f.wantStale(crashed)
	f.wantStale(exited)
	f.wantEnded(e.SessionID, EndSessionEnded)
	_, err := sessions.Heartbeat(context.Background(), f.robot, c.SessionID)
	wantCode(t, err, contract.Stale)
}

func TestStaleClaimsAreReleasedInBatches(t *testing.T) {
	f := newStaleFixture(t)
	for i := range StaleBatch + 1 {
		tk := f.create(ticket.Ready, fmt.Sprintf("Ticket %d", i))
		f.exec(`UPDATE ticket SET stage = 'in_progress' WHERE id = ?`, tk.ID)
		f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at, last_seen_itime) VALUES (?, ?, ?, 'claim', 3, 5, ?)`, tk.ID, f.board, f.robot.AccountID, i)
	}
	now := defaultTimeout + 1000
	if !f.run(now) {
		t.Error("a full batch reports no more work")
	}
	if n := f.count(`SELECT COUNT(*) FROM claim`); n != 1 {
		t.Errorf("%d claims left after the first batch, want 1", n)
	}
	if f.run(now) {
		t.Error("the last batch reports more work")
	}
	if n := f.count(`SELECT COUNT(*) FROM claim`); n != 0 {
		t.Errorf("%d claims left after the second batch", n)
	}
}

func TestFailedReleaseChangesNothingAndTheOthersGoOn(t *testing.T) {
	f := newStaleFixture(t)
	broken := f.create(ticket.Ready, "Broken")
	f.mustClaim(f.robot, broken, Options{})
	fine := f.create(ticket.Ready, "Fine")
	f.mustClaim(f.other, fine, Options{})
	f.exec(fmt.Sprintf(`CREATE TRIGGER broken BEFORE UPDATE ON ticket WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'broken'); END`, broken.ID))

	if _, err := f.releaser.Run(context.Background(), f.itime+defaultTimeout+1); err == nil {
		t.Error("the failed release is not reported")
	}
	f.wantHeld(broken, ticket.InProgress)
	f.wantStale(fine)
}

func TestStaleReasonCountsWholeMinutes(t *testing.T) {
	for silent, want := range map[time.Duration]string{
		40 * time.Second:             "1 min",
		30*time.Minute + time.Second: "30 min",
		59*time.Minute + time.Second: "59 min",
	} {
		if got := staleReason("robot", silent.Milliseconds()); got != "Previous claim by robot went stale after "+want+" of no heartbeat" {
			t.Errorf("reason after %v = %q", silent, got)
		}
	}
}
