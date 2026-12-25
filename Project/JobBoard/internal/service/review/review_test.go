package review

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const staleTimeout = int64(30 * time.Minute / time.Millisecond)

type fixture struct {
	t                        *testing.T
	st                       *store.Store
	pipeline                 *write.Pipeline
	tickets                  *ticket.Service
	claims                   *claim.Service
	svc                      *Service
	itime                    int64
	board                    int64
	waiters                  *events.Waiters
	alice, bob, robot, other auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, itime: 5000}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.board = f.exec(`INSERT INTO board (key, name, default_branch, created_at, updated_at) VALUES ('GJ', 'GJ', 'main', 1, 1)`)
	f.alice = f.member("alice", auth.KindHuman)
	f.bob = f.member("bob", auth.KindHuman)
	f.robot = f.member("robot", auth.KindAgent)
	f.other = f.member("other", auth.KindAgent)
	itime := func() int64 { return f.itime }
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	f.pipeline = write.New(st, func() time.Time {
		now = now.Add(time.Second)
		return now
	})
	f.tickets = ticket.New(st, f.pipeline, itime)
	f.claims = claim.New(st, f.pipeline, f.tickets, itime)
	f.waiters = events.NewWaiters(st, nil)
	f.waiters.Attach(f.pipeline)
	f.claims.WaitWith(f.waiters)
	f.svc = New(f.claims)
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

func (f *fixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.st.Task.Writer.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) member(name string, kind auth.Kind) auth.Principal {
	f.t.Helper()
	id := f.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, 1)`, name, name, string(kind))
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?, ?, 1)`, f.board, id)
	return auth.Principal{AccountID: id, Kind: kind, Name: name, Scope: auth.ScopeFull}
}

func (f *fixture) model(name string) {
	f.t.Helper()
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, 'review_model', ?, 1)`, f.board, `"`+name+`"`)
}

func actor(p auth.Principal) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}}
}

func (f *fixture) must(t ticket.Ticket, err error) ticket.Ticket {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *fixture) ready(title string) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Create(context.Background(), actor(f.alice), "GJ", ticket.Fields{Title: title, Column: "ready"}))
}

func (f *fixture) claimed(p auth.Principal) (tk ticket.Ticket, session string) {
	f.t.Helper()
	tk = f.ready("Work")
	c, err := f.claims.Claim(context.Background(), actor(p), tk.Ref, claim.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	return c.Ticket, c.SessionID
}

func (f *fixture) inReview(author auth.Principal) ticket.Ticket {
	f.t.Helper()
	tk, _ := f.claimed(author)
	return f.must(f.svc.HandOverToReview(context.Background(), actor(author), tk.Ref))
}

func (f *fixture) reviewClaim(tk ticket.Ticket, p auth.Principal) {
	f.t.Helper()
	id := f.exec(`INSERT INTO agent_session (public_id, account_id, ticket_id, kind, started_at) VALUES (?, ?, ?, 'review', 1)`, "review-"+tk.Ref, p.AccountID, tk.ID)
	f.exec(`INSERT INTO review_claim (ticket_id, board_id, account_id, agent_session_id, epoch, claimed_at, last_seen_itime) VALUES (?, ?, ?, ?, 1, 1, 1)`, tk.ID, f.board, p.AccountID, id)
}

func (f *fixture) approve(p auth.Principal, tk ticket.Ticket) (ticket.Ticket, error) {
	return f.svc.Approve(context.Background(), actor(p), tk.Ref)
}

func (f *fixture) requestChanges(p auth.Principal, tk ticket.Ticket) (ticket.Ticket, error) {
	return f.svc.RequestChanges(context.Background(), actor(p), tk.Ref, ticket.CommentText{Body: "Add a test"})
}

func (f *fixture) endReason(session string) string {
	f.t.Helper()
	var reason string
	if err := f.st.Task.Writer.QueryRow(`SELECT COALESCE(end_reason, '') FROM agent_session WHERE public_id = ?`, session).Scan(&reason); err != nil {
		f.t.Fatal(err)
	}
	return reason
}

func (f *fixture) runStaleJob(now int64) {
	f.t.Helper()
	if _, err := claim.NewStaleReleaser(f.st, f.pipeline).Run(context.Background(), now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) show(tk ticket.Ticket) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Show(context.Background(), f.alice.AccountID, tk.Ref))
}

func wantCode(t *testing.T, err error, code contract.Code) errs.Details {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error = %v (code %q), want %q", err, got, code)
	}
	d, _ := errs.DetailsOf(err)
	return d
}

func TestHandOverEndsTheClaimAndPlacesAHold(t *testing.T) {
	for _, by := range []string{"holder", "human"} {
		t.Run(by, func(t *testing.T) {
			f := newFixture(t)
			tk, session := f.claimed(f.robot)
			p := f.robot
			if by == "human" {
				p = f.alice
			}
			got := f.must(f.svc.HandOverToReview(context.Background(), actor(p), tk.Ref))
			if got.Column != ticket.Review || got.Author != "robot" || got.Claim == nil || got.Claim.Kind != claim.KindReviewHold || got.Claim.Holder != "robot" {
				t.Errorf("ticket in %s by %q with %+v", got.Column, got.Author, got.Claim)
			}
			if reason := f.endReason(session); reason != claim.EndReview {
				t.Errorf("session ended because %q", reason)
			}
			if f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND review_entered_at IS NOT NULL`, tk.ID) != 1 {
				t.Error("review_entered_at is not set")
			}
			if f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = 'claim.review_hold'`, tk.ID) != 1 {
				t.Error("the hold is not in the history")
			}
		})
	}
}

func TestWhoAndWhatCanBeHandedOver(t *testing.T) {
	f := newFixture(t)
	tk, _ := f.claimed(f.robot)
	_, err := f.svc.HandOverToReview(context.Background(), actor(f.other), tk.Ref)
	if d := wantCode(t, err, contract.Forbidden); d.Holder != "robot" {
		t.Errorf("details = %+v", d)
	}
	_, err = f.svc.HandOverToReview(context.Background(), actor(f.alice), f.ready("Unclaimed").Ref)
	wantCode(t, err, contract.Conflict)
	f.must(f.svc.HandOverToReview(context.Background(), actor(f.robot), tk.Ref))
	_, err = f.svc.HandOverToReview(context.Background(), actor(f.robot), tk.Ref)
	wantCode(t, err, contract.Conflict)
}

func TestAHoldDoesNotCountTowardTheLimitAndNeverGoesStale(t *testing.T) {
	f := newFixture(t)
	held := f.inReview(f.robot)
	f.claimed(f.robot)
	f.runStaleJob(f.itime + 100*staleTimeout)
	if got := f.show(held); got.Column != ticket.Review || got.Claim == nil || got.Claim.Kind != claim.KindReviewHold {
		t.Errorf("held ticket in %s with %+v", got.Column, got.Claim)
	}
}

func TestAHumanApprovesUnderEveryModel(t *testing.T) {
	for _, model := range []string{"human", "agent", "mixed"} {
		t.Run(model, func(t *testing.T) {
			f := newFixture(t)
			f.model(model)
			tk := f.inReview(f.robot)
			f.reviewClaim(tk, f.other)
			f.itime = 9000
			got := f.must(f.approve(f.alice, tk))
			if got.Column != ticket.Done || got.DoneAt.IsZero() || got.Claim != nil || got.Reviewer != nil || got.Author != "robot" {
				t.Errorf("approved = %+v", got)
			}
			if f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND done_itime = 9000`, tk.ID) != 1 {
				t.Error("done_itime is not the instance time")
			}
			if reason := f.endReason("review-" + tk.Ref); reason != claim.EndApproved {
				t.Errorf("review session ended because %q", reason)
			}
		})
	}
}

func TestAnAgentReviewsOnlyWithAReviewClaimAndTheModel(t *testing.T) {
	for _, c := range []struct {
		model            string
		reviewer         bool
		approve, changes contract.Code
	}{
		{"human", true, contract.ReviewNotEnabled, contract.ReviewNotEnabled},
		{"agent", false, contract.Forbidden, contract.Forbidden},
		{"agent", true, contract.OK, contract.OK},
		{"mixed", false, contract.Forbidden, contract.Forbidden},
		{"mixed", true, contract.OK, contract.OK},
	} {
		f := newFixture(t)
		f.model(c.model)
		tk := f.inReview(f.robot)
		if c.reviewer {
			f.reviewClaim(tk, f.other)
		}
		_, err := f.approve(f.other, tk)
		wantCode(t, err, c.approve)
		if c.approve == contract.OK {
			f.must(f.tickets.Close(context.Background(), actor(f.alice), tk.Ref, ticket.Closing{}))
			tk = f.inReview(f.robot)
			f.reviewClaim(tk, f.other)
		}
		_, err = f.requestChanges(f.other, tk)
		wantCode(t, err, c.changes)
	}
}

func TestAnAuthorNeverReviewsTheirOwnTicket(t *testing.T) {
	for _, kind := range []auth.Kind{auth.KindHuman, auth.KindAgent} {
		f := newFixture(t)
		f.model("agent")
		author := f.alice
		if kind == auth.KindAgent {
			author = f.robot
		}
		tk := f.inReview(author)
		_, err := f.approve(author, tk)
		wantCode(t, err, contract.Forbidden)
		_, err = f.requestChanges(author, tk)
		wantCode(t, err, contract.Forbidden)
		if got := f.show(tk); got.Column != ticket.Review || got.Comments != 0 {
			t.Errorf("ticket in %s with %d comments", got.Column, got.Comments)
		}
		if got := f.must(f.tickets.Move(context.Background(), actor(author), tk.Ref, "done", nil)); got.Column != ticket.Done || got.Claim != nil {
			t.Errorf("moved to %s with %+v", got.Column, got.Claim)
		}
	}
}

func TestTheAuthorOfAReopenedTicketStillCannotApproveIt(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.alice)
	f.must(f.tickets.Close(context.Background(), actor(f.alice), tk.Ref, ticket.Closing{}))
	_, err := f.tickets.Reopen(context.Background(), actor(f.alice), tk.Ref, "done")
	wantCode(t, err, contract.Forbidden)
	f.exec(`UPDATE ticket SET review_entered_at = NULL WHERE id = ?`, tk.ID)
	f.must(f.tickets.Reopen(context.Background(), actor(f.alice), tk.Ref, "review"))
	if f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND review_entered_at IS NOT NULL`, tk.ID) != 1 {
		t.Error("reopening into Review did not set review_entered_at")
	}
	_, err = f.approve(f.alice, tk)
	wantCode(t, err, contract.Forbidden)
	f.must(f.approve(f.bob, tk))
}

func TestRequestChangesReturnsTheClaimToItsAgentAuthor(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.robot)
	f.reviewClaim(tk, f.other)
	f.exec(`UPDATE ticket SET agent_approved_at = 7, agent_approved_by = ? WHERE id = ?`, f.other.AccountID, tk.ID)
	f.itime = 80_000
	got := f.must(f.requestChanges(f.alice, tk))
	if got.Column != ticket.InProgress || got.Attention || got.Comments != 1 || got.Reviewer != nil || got.Claim == nil || got.Claim.Kind != claim.KindClaim || got.Claim.Holder != "robot" {
		t.Errorf("sent back = %+v, claim %+v", got, got.Claim)
	}
	if f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND agent_session_id IS NULL AND last_seen_itime = 80000 AND last_seen_at IS NOT NULL`, tk.ID) != 1 {
		t.Error("the claim is not last seen at the moment it was sent back, without a session")
	}
	if f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND agent_approved_at IS NULL AND agent_approved_by IS NULL`, tk.ID) != 1 {
		t.Error("the agent approval was kept")
	}
	if reason := f.endReason("review-" + tk.Ref); reason != claim.EndChanges {
		t.Errorf("review session ended because %q", reason)
	}
	if f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = 'review.request_changes' AND actor_id = ?`, tk.ID, f.alice.AccountID) != 1 {
		t.Error("the request is not in the history")
	}

	f.runStaleJob(80_000 + staleTimeout)
	if f.show(tk).Column != ticket.InProgress {
		t.Fatal("the returned claim went stale too early")
	}
	c, err := f.claims.ClaimNext(context.Background(), actor(f.robot), "GJ", claim.NextFilter{}, claim.Options{})
	if err != nil || c.Ticket.Ref != tk.Ref || c.SessionID == "" {
		t.Errorf("claim-next = %+v, %v; want the returned ticket", c, err)
	}
}

func TestAReturnedClaimNobodyPicksUpGoesStale(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.robot)
	f.must(f.requestChanges(f.alice, tk))
	f.runStaleJob(f.itime + staleTimeout + 1)
	if got := f.show(tk); got.Column != ticket.Ready || !got.Attention || got.Claim != nil {
		t.Errorf("ticket in %s, attention %v, claim %+v", got.Column, got.Attention, got.Claim)
	}
}

func TestAClaimReturnedToAHumanNeverGoesStale(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.bob)
	f.must(f.requestChanges(f.alice, tk))
	f.runStaleJob(f.itime + 100*staleTimeout)
	if got := f.show(tk); got.Column != ticket.InProgress || got.Claim == nil || got.Claim.Holder != "bob" {
		t.Errorf("ticket in %s with %+v", got.Column, got.Claim)
	}
}

func TestATicketWithoutAnActiveAuthorGoesToReadyWithAttention(t *testing.T) {
	f := newFixture(t)
	disabled := f.inReview(f.robot)
	f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.robot.AccountID)
	unheld := f.must(f.tickets.Move(context.Background(), actor(f.alice), f.ready("Never claimed").Ref, "review", nil))
	for _, c := range []struct {
		tk     ticket.Ticket
		reason string
	}{{disabled, "robot is disabled"}, {unheld, "no author"}} {
		got := f.must(f.requestChanges(f.alice, c.tk))
		if got.Column != ticket.Ready || !got.Attention || !strings.Contains(got.AttentionReason, c.reason) || got.Claim != nil || got.Comments != 1 || got.ApprovedBy != "alice" {
			t.Errorf("sent back = %+v, want ready with attention for %q", got, c.reason)
		}
	}
}

func TestAnUnapprovedTicketWithoutAnAuthorGoesToBacklog(t *testing.T) {
	for _, approved := range []bool{true, false} {
		f := newFixture(t)
		f.model("agent")
		tk := f.inReview(f.robot)
		f.reviewClaim(tk, f.other)
		f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.robot.AccountID)
		want := ticket.Ready
		if !approved {
			want = ticket.Backlog
			f.exec(`UPDATE ticket SET approved_at = NULL, approved_by = NULL WHERE id = ?`, tk.ID)
		}
		got := f.must(f.requestChanges(f.other, tk))
		if got.Column != want || !got.Attention || got.ApprovedAt.IsZero() == approved {
			t.Errorf("approved %v: ticket in %s, attention %v, approved at %v", approved, got.Column, got.Attention, got.ApprovedAt)
		}
	}
}

func TestRequestChangesNeedsACommentAndATicketInReview(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.robot)
	_, err := f.svc.RequestChanges(context.Background(), actor(f.alice), tk.Ref, ticket.CommentText{Body: "  "})
	wantCode(t, err, contract.InvalidInput)
	working, _ := f.claimed(f.robot)
	_, err = f.requestChanges(f.alice, working)
	wantCode(t, err, contract.Conflict)
	_, err = f.approve(f.alice, working)
	wantCode(t, err, contract.Conflict)
	f.must(f.tickets.Close(context.Background(), actor(f.alice), tk.Ref, ticket.Closing{}))
	_, err = f.requestChanges(f.alice, tk)
	wantCode(t, err, contract.Conflict)
	_, err = f.approve(f.alice, tk)
	wantCode(t, err, contract.Conflict)
}

func TestABlockedTicketIsNotSentBackToInProgress(t *testing.T) {
	f := newFixture(t)
	tk, blocker := f.inReview(f.robot), f.ready("Blocker")
	f.must(f.tickets.AddDependency(context.Background(), actor(f.alice), tk.Ref, blocker.Ref))
	_, err := f.requestChanges(f.alice, tk)
	if d := wantCode(t, err, contract.Blocked); len(d.Blockers) != 1 || d.Blockers[0] != blocker.Number {
		t.Errorf("details = %+v", d)
	}
	if got := f.show(tk); got.Column != ticket.Review || got.Comments != 0 {
		t.Errorf("ticket in %s with %d comments", got.Column, got.Comments)
	}
}

func TestAMergeTicketIsApprovedOnlyWhenItsBlockersAreFinished(t *testing.T) {
	f := newFixture(t)
	tk, blocker := f.inReview(f.robot), f.ready("Part")
	f.exec(`UPDATE ticket SET is_merge_ticket = 1 WHERE id = ?`, tk.ID)
	f.must(f.tickets.AddDependency(context.Background(), actor(f.alice), tk.Ref, blocker.Ref))
	_, err := f.approve(f.alice, tk)
	wantCode(t, err, contract.Blocked)
	f.must(f.tickets.Move(context.Background(), actor(f.alice), blocker.Ref, "done", nil))
	if got := f.must(f.approve(f.alice, tk)); got.Column != ticket.Done {
		t.Errorf("column = %s", got.Column)
	}
}

func TestLeavingReviewReleasesTheHold(t *testing.T) {
	f := newFixture(t)
	for _, to := range []string{"backlog", "ready", "done", "closed"} {
		tk := f.inReview(f.robot)
		if to == "closed" {
			f.must(f.tickets.Close(context.Background(), actor(f.alice), tk.Ref, ticket.Closing{}))
		} else {
			f.must(f.tickets.Move(context.Background(), actor(f.alice), tk.Ref, to, nil))
		}
		if got := f.show(tk); got.Claim != nil {
			t.Errorf("%s: hold = %+v", to, got.Claim)
		}
	}
}

func TestATakeoverNoticeEndsWithTheHandOver(t *testing.T) {
	f := newFixture(t)
	tk, session := f.claimed(f.robot)
	f.must(f.claims.Takeover(context.Background(), actor(f.alice), tk.Ref, true))
	title := "Mine"
	edit := func() error {
		_, err := f.tickets.Edit(context.Background(), actor(f.robot), tk.Ref, ticket.Patch{Title: &title}, f.show(tk).Revision)
		return err
	}
	comment := func() error {
		_, err := f.tickets.AddComment(context.Background(), actor(f.robot), tk.Ref, ticket.CommentText{Body: "Note"})
		return err
	}
	wantCode(t, edit(), contract.TakenOver)
	wantCode(t, comment(), contract.TakenOver)

	f.must(f.svc.HandOverToReview(context.Background(), actor(f.alice), tk.Ref))
	if d := wantCode(t, edit(), contract.Forbidden); d.Holder != "alice" {
		t.Errorf("details in review = %+v", d)
	}
	wantCode(t, comment(), contract.OK)

	f.must(f.requestChanges(f.bob, tk))
	if d := wantCode(t, edit(), contract.Forbidden); d.Holder != "alice" {
		t.Errorf("details after request-changes = %+v", d)
	}
	wantCode(t, comment(), contract.OK)
	if reason := f.endReason(session); reason != claim.EndTakenOver {
		t.Errorf("the old session ended because %q", reason)
	}
}

func TestATicketSentToReadyIsNotAStaleHandoff(t *testing.T) {
	for _, held := range []bool{true, false} {
		f := newFixture(t)
		tk, _ := f.claimed(f.robot)
		f.runStaleJob(f.itime + staleTimeout + 1)
		if held {
			if _, err := f.claims.Claim(context.Background(), actor(f.robot), tk.Ref, claim.Options{}); err != nil {
				t.Fatal(err)
			}
			f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.robot.AccountID)
		}
		f.must(f.tickets.Move(context.Background(), actor(f.alice), tk.Ref, "review", nil))
		if got := f.must(f.requestChanges(f.alice, tk)); got.Column != ticket.Ready || !got.Attention {
			t.Fatalf("ticket in %s, attention %v", got.Column, got.Attention)
		}
		if _, err := f.claims.Claim(context.Background(), actor(f.other), tk.Ref, claim.Options{}); err != nil {
			t.Fatal(err)
		}
		if f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND taken_over_from IS NULL`, tk.ID) != 1 {
			t.Errorf("held %v: the claim is recorded as a stale handoff", held)
		}
	}
}

type waited struct {
	claimed claim.Claimed
	err     error
}

func (f *fixture) waitForWork(p auth.Principal, filter claim.NextFilter) <-chan waited {
	f.t.Helper()
	want := f.waiters.Parked(f.board) + 1
	out := make(chan waited, 1)
	go func() {
		c, err := f.claims.ClaimNextWait(f.t.Context(), actor(p), "GJ", filter, claim.Options{}, 30*time.Second)
		out <- waited{c, err}
	}()
	for deadline := time.Now().Add(10 * time.Second); f.waiters.Parked(f.board) != want; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatal("the request does not wait")
		}
	}
	return out
}

func (f *fixture) wantWork(out <-chan waited, tk ticket.Ticket) {
	f.t.Helper()
	select {
	case got := <-out:
		if got.err != nil || got.claimed.Ticket.Ref != tk.Ref || got.claimed.SessionID == "" {
			f.t.Errorf("claim-next = %+v, %v; want %s", got.claimed, got.err, tk.Ref)
		}
	case <-time.After(10 * time.Second):
		f.t.Fatalf("nobody was woken for %s", tk.Ref)
	}
}

func TestRequestChangesWakesItsWaitingAuthor(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.robot)
	f.waitForWork(f.other, claim.NextFilter{})
	author := f.waitForWork(f.robot, claim.NextFilter{OnlyMine: true})
	f.must(f.requestChanges(f.alice, tk))
	f.wantWork(author, tk)
	if n := f.waiters.Parked(f.board); n != 1 {
		t.Errorf("%d requests still wait, want the other agent's", n)
	}
}

func TestATicketSentToReadyWakesAWaiter(t *testing.T) {
	f := newFixture(t)
	tk := f.inReview(f.robot)
	f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.robot.AccountID)
	other := f.waitForWork(f.other, claim.NextFilter{})
	f.must(f.requestChanges(f.alice, tk))
	f.wantWork(other, tk)
}
