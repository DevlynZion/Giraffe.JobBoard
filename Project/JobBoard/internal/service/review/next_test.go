package review

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

func (f *fixture) reviewNext(p auth.Principal) (claim.Claimed, error) {
	return f.svc.ReviewNext(context.Background(), actor(p), "gj", claim.Options{}, 0)
}

func (f *fixture) mustReview(p auth.Principal, want ticket.Ticket) claim.Claimed {
	f.t.Helper()
	c, err := f.reviewNext(p)
	if err != nil {
		f.t.Fatal(err)
	}
	if c.Ticket.ID != want.ID {
		f.t.Fatalf("%s got %s to review, want %s", p.Name, c.Ticket.Ref, want.Ref)
	}
	return c
}

type reviewOutcome struct {
	claimed claim.Claimed
	err     error
}

func (f *fixture) waitForReview(p auth.Principal) <-chan reviewOutcome {
	f.t.Helper()
	parked := f.waiters.ParkedReviews(f.board)
	out := make(chan reviewOutcome, 1)
	go func() {
		c, err := f.svc.ReviewNext(f.t.Context(), actor(p), "GJ", claim.Options{}, 30*time.Second)
		out <- reviewOutcome{claimed: c, err: err}
	}()
	f.wantReviewers(parked + 1)
	return out
}

func (f *fixture) wantReviewers(n int) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.waiters.ParkedReviews(f.board) != n {
		if time.Now().After(deadline) {
			f.t.Fatalf("%d requests wait for a review, want %d", f.waiters.ParkedReviews(f.board), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *fixture) wantWoken(out <-chan reviewOutcome, tk ticket.Ticket) {
	f.t.Helper()
	select {
	case o := <-out:
		if o.err != nil || o.claimed.Ticket.ID != tk.ID {
			f.t.Fatalf("the waiting reviewer got %q (%v), want %s", o.claimed.Ticket.Ref, o.err, tk.Ref)
		}
	case <-time.After(10 * time.Second):
		f.t.Fatal("the waiting reviewer was not answered")
	}
}

func TestReviewNextGivesAReviewClaim(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	tk := f.inReview(f.robot)
	f.itime = 7000
	started := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	c, err := f.svc.ReviewNext(context.Background(), actor(f.other), "gj", claim.Options{ProcessID: 42, ProcessStartedAt: started}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Ticket
	if got.ID != tk.ID || got.Column != ticket.Review || got.Claim == nil || got.Claim.Holder != "robot" || got.Reviewer == nil || got.Reviewer.Holder != "other" || got.Revision != tk.Revision {
		t.Errorf("ticket = %+v, claim %+v, reviewer %+v", got, got.Claim, got.Reviewer)
	}
	if c.SessionID == "" || c.HeartbeatInterval <= 0 || len(c.Warnings) != 0 {
		t.Errorf("claimed = %+v", c)
	}
	if f.count(`SELECT COUNT(*) FROM review_claim r JOIN agent_session s ON s.id = r.agent_session_id
		WHERE s.public_id = ? AND s.kind = 'review' AND s.process_id = 42 AND s.ended_at IS NULL AND r.account_id = ? AND r.epoch = 1 AND r.last_seen_itime = 7000 AND r.last_seen_at IS NOT NULL`, c.SessionID, f.other.AccountID) != 1 {
		t.Error("the review claim and its session are not recorded")
	}
	if f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = 'review.claim' AND actor_id = ?`, tk.ID, f.other.AccountID) != 1 {
		t.Error("the review claim is not in the history")
	}
	if f.count(`SELECT COUNT(*) FROM board_event WHERE entity = 'claim' AND entity_id = ? AND json_extract(change, '$.review_claim.holder') = 'other'`, tk.ID) != 1 {
		t.Error("the review claim has no board event")
	}
}

func TestReviewNextRefusals(t *testing.T) {
	f := newFixture(t)
	f.inReview(f.robot)
	for _, p := range []auth.Principal{f.other, f.alice} {
		_, err := f.svc.ReviewNext(context.Background(), actor(p), "GJ", claim.Options{}, time.Minute)
		wantCode(t, err, contract.ReviewNotEnabled)
	}
	f.model("agent")
	_, err := f.reviewNext(f.alice)
	wantCode(t, err, contract.Forbidden)
	_, err = f.reviewNext(auth.Principal{})
	wantCode(t, err, contract.IdentityNotResolved)
	_, err = f.svc.ReviewNext(context.Background(), actor(f.other), "XX", claim.Options{}, 0)
	wantCode(t, err, contract.NotFound)
	_, err = f.svc.ReviewNext(context.Background(), actor(f.other), "GJ", claim.Options{ProcessID: 7}, 0)
	wantCode(t, err, contract.InvalidInput)
	if f.count(`SELECT COUNT(*) FROM review_claim`) != 0 {
		t.Error("a refused review-next left a review claim")
	}
}

func TestReviewNextOffersOnlyWhatTheCallerMayReview(t *testing.T) {
	f := newFixture(t)
	f.model("mixed")
	own := f.inReview(f.robot)
	_, err := f.reviewNext(f.robot)
	wantCode(t, err, contract.NoWork)

	f.must(f.tickets.Move(context.Background(), actor(f.alice), f.ready("Never claimed").Ref, "review", nil))
	f.mustReview(f.other, own)
	third := f.member("third", auth.KindAgent)
	_, err = f.reviewNext(third)
	wantCode(t, err, contract.NoWork)

	f.must(f.approve(f.other, own))
	_, err = f.reviewNext(third)
	wantCode(t, err, contract.NoWork)
	f.exec(`UPDATE board_setting SET value = '"agent"' WHERE key = 'review_model'`)
	f.mustReview(third, own)
}

func TestReviewNextTakesPriorityThenTheLongestWaiting(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, 'max_active_claims_per_agent', '9', 1)`, f.board)
	first, second, urgent := f.inReview(f.robot), f.inReview(f.robot), f.inReview(f.robot)
	f.exec(`UPDATE ticket SET priority = 0 WHERE id = ?`, urgent.ID)
	f.exec(`UPDATE ticket SET review_entered_at = 1 WHERE id = ?`, second.ID)
	f.mustReview(f.other, urgent)
	f.mustReview(f.other, second)
	f.mustReview(f.other, first)
}

func TestReviewClaimsCountTowardTheLimit(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	tk := f.inReview(f.robot)
	f.inReview(f.robot)
	f.mustReview(f.other, tk)
	_, err := f.reviewNext(f.other)
	wantCode(t, err, contract.ClaimLimit)
	work := f.ready("Work")
	_, err = f.claims.Claim(context.Background(), actor(f.other), work.Ref, claim.Options{})
	wantCode(t, err, contract.ClaimLimit)

	f.must(f.approve(f.other, tk))
	if _, err := f.claims.Claim(context.Background(), actor(f.other), work.Ref, claim.Options{}); err != nil {
		t.Fatal(err)
	}
	_, err = f.reviewNext(f.other)
	wantCode(t, err, contract.ClaimLimit)
}

func TestConcurrentReviewersGetDifferentTickets(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	const tickets, reviewers = 4, 7
	for range tickets {
		f.inReview(f.robot)
	}
	var agents []auth.Principal
	for i := range reviewers {
		agents = append(agents, f.member("reviewer-"+string(rune('a'+i)), auth.KindAgent))
	}
	results := make([]reviewOutcome, reviewers)
	var wg sync.WaitGroup
	for i, p := range agents {
		wg.Go(func() {
			c, err := f.reviewNext(p)
			results[i] = reviewOutcome{claimed: c, err: err}
		})
	}
	wg.Wait()
	won := map[int64]bool{}
	for _, r := range results {
		if r.err != nil {
			wantCode(t, r.err, contract.NoWork)
			continue
		}
		if won[r.claimed.Ticket.ID] {
			t.Errorf("%s was given out twice", r.claimed.Ticket.Ref)
		}
		won[r.claimed.Ticket.ID] = true
	}
	if len(won) != tickets {
		t.Errorf("%d tickets were given out, want %d", len(won), tickets)
	}
}

func TestAnAgentApprovalFinishesTheReviewUnderTheAgentModel(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	tk := f.inReview(f.robot)
	c := f.mustReview(f.other, tk)
	got := f.must(f.approve(f.other, tk))
	if got.Column != ticket.Done || got.Claim != nil || got.Reviewer != nil || got.AgentApprovedBy != "" {
		t.Errorf("approved = %+v", got)
	}
	if reason := f.endReason(c.SessionID); reason != claim.EndApproved {
		t.Errorf("review session ended because %q", reason)
	}
}

func TestMixedReviewNeedsAnAgentAndThenAHuman(t *testing.T) {
	f := newFixture(t)
	f.model("mixed")
	tk := f.inReview(f.robot)
	c := f.mustReview(f.other, tk)
	got := f.must(f.approve(f.other, tk))
	if got.Column != ticket.Review || got.AgentApprovedBy != "other" || got.AgentApprovedAt.IsZero() || got.Reviewer != nil || got.Claim == nil || got.Claim.Kind != claim.KindReviewHold || got.Revision != tk.Revision+1 {
		t.Errorf("after the agent's approval = %+v", got)
	}
	if reason := f.endReason(c.SessionID); reason != claim.EndApproved {
		t.Errorf("review session ended because %q", reason)
	}
	if f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = 'review.approve' AND actor_id = ?`, tk.ID, f.other.AccountID) != 1 {
		t.Error("the agent's approval is not in the history")
	}
	_, err := f.approve(f.other, tk)
	wantCode(t, err, contract.Forbidden)

	got = f.must(f.approve(f.alice, tk))
	if got.Column != ticket.Done || got.AgentApprovedBy != "" || !got.AgentApprovedAt.IsZero() {
		t.Errorf("after the human's approval = %+v", got)
	}
}

func TestAnAgentCannotApproveABlockedMergeTicketUnderMixed(t *testing.T) {
	f := newFixture(t)
	f.model("mixed")
	tk, blocker := f.inReview(f.robot), f.ready("Blocker")
	f.exec(`UPDATE ticket SET is_merge_ticket = 1 WHERE id = ?`, tk.ID)
	f.must(f.tickets.AddDependency(context.Background(), actor(f.alice), tk.Ref, blocker.Ref))
	f.mustReview(f.other, tk)
	_, err := f.approve(f.other, tk)
	wantCode(t, err, contract.Blocked)
	if got := f.show(tk); got.AgentApprovedBy != "" || got.Reviewer == nil {
		t.Errorf("approved by %q, reviewer %+v", got.AgentApprovedBy, got.Reviewer)
	}
}

func TestAReviewerSendsTheTicketBackAndMayReviewItAgain(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	tk := f.inReview(f.robot)
	c := f.mustReview(f.other, tk)
	got := f.must(f.requestChanges(f.other, tk))
	if got.Column != ticket.InProgress || got.Claim == nil || got.Claim.Holder != "robot" || got.Comments != 1 {
		t.Errorf("sent back = %+v", got)
	}
	if reason := f.endReason(c.SessionID); reason != claim.EndChanges {
		t.Errorf("review session ended because %q", reason)
	}
	f.must(f.svc.HandOverToReview(context.Background(), actor(f.robot), tk.Ref))
	f.mustReview(f.other, tk)
}

func TestAReviewerCannotMoveTheTicketInstead(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	tk := f.inReview(f.robot)
	f.mustReview(f.other, tk)
	for _, to := range []string{"backlog", "ready", "in_progress", "review"} {
		_, err := f.tickets.Move(context.Background(), actor(f.other), tk.Ref, to, &ticket.Position{Top: true})
		wantCode(t, err, contract.Forbidden)
	}
	if got := f.show(tk); got.Column != ticket.Review || got.Reviewer == nil {
		t.Errorf("ticket in %s, reviewer %+v", got.Column, got.Reviewer)
	}
}

func TestAStaleReviewClaimIsReleasedAndWakesAReviewer(t *testing.T) {
	f := newFixture(t)
	f.model("mixed")
	tk := f.inReview(f.robot)
	c := f.mustReview(f.other, tk)
	waiting := f.waitForReview(f.member("third", auth.KindAgent))
	f.runStaleJob(f.itime + staleTimeout)
	f.wantReviewers(1)
	f.runStaleJob(f.itime + staleTimeout + 1)
	f.wantWoken(waiting, tk)
	if reason := f.endReason(c.SessionID); reason != claim.EndStale {
		t.Errorf("review session ended because %q", reason)
	}
	_, err := f.approve(f.other, tk)
	wantCode(t, err, contract.Forbidden)
}

func TestATicketEnteringReviewWakesOneReviewer(t *testing.T) {
	f := newFixture(t)
	f.model("mixed")
	own := f.waitForReview(f.robot)
	first := f.waitForReview(f.other)
	second := f.waitForReview(f.member("third", auth.KindAgent))
	f.ready("Nothing to review")
	tk := f.inReview(f.robot)
	f.wantWoken(first, tk)
	f.wantReviewers(2)

	f.must(f.approve(f.other, tk))
	f.wantReviewers(2)
	next := f.inReview(f.bob)
	f.wantWoken(own, next)
	f.must(f.requestChanges(f.alice, next))
	f.must(f.svc.HandOverToReview(context.Background(), actor(f.bob), next.Ref))
	f.wantWoken(second, next)
}

func TestWaitingReviewersAndWaitingAuthorsStandInDifferentLines(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	reviewer := f.waitForReview(f.other)
	work := make(chan error, 1)
	third := f.member("third", auth.KindAgent)
	go func() {
		_, err := f.claims.ClaimNextWait(t.Context(), actor(third), "GJ", claim.NextFilter{}, claim.Options{}, 30*time.Second)
		work <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for f.waiters.Parked(f.board) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("claim-next does not wait")
		}
		time.Sleep(time.Millisecond)
	}
	f.ready("Work")
	if err := <-work; err != nil {
		t.Fatal(err)
	}
	f.wantReviewers(1)
	f.wantWoken(reviewer, f.inReview(f.robot))
}

func TestAWaitWithoutATicketToReviewEndsWithNoWork(t *testing.T) {
	f := newFixture(t)
	f.model("agent")
	_, err := f.svc.ReviewNext(context.Background(), actor(f.other), "GJ", claim.Options{}, 30*time.Millisecond)
	wantCode(t, err, contract.NoWork)
	f.wantReviewers(0)
}
