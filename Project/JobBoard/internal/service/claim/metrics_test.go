package claim

import (
	"context"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

func TestOnlyAttemptsOnClaimedTicketsCountAsLostRaces(t *testing.T) {
	f := newFixture(t)
	f.svc.Metrics = metrics.NewRegistry(nil)
	tk := f.create(ticket.Ready, "Wanted")
	backlog := f.create(ticket.Backlog, "Not ready")
	f.mustClaim(f.robot, tk, Options{})
	if _, err := f.svc.Claim(context.Background(), f.actor(f.other), backlog.Ref, Options{}); contract.CodeOf(err) != contract.Conflict {
		t.Errorf("claim from backlog = %v", err)
	}
	if n := f.svc.Metrics.Counts().LostClaimRaces; n != 0 {
		t.Errorf("lost races = %d before any, want 0", n)
	}
	if _, err := f.svc.Claim(context.Background(), f.actor(f.other), tk.Ref, Options{}); contract.CodeOf(err) != contract.AlreadyClaimed {
		t.Errorf("second claim = %v", err)
	}
	if n := f.svc.Metrics.Counts().LostClaimRaces; n != 1 {
		t.Errorf("lost races = %d, want 1", n)
	}
}

func TestClaimNextAnswerTimeLeavesOutTheWait(t *testing.T) {
	f := newWaitFixture(t)
	f.svc.Metrics = metrics.NewRegistry(nil)
	const wait, attempt = 1500 * time.Millisecond, 20 * time.Millisecond
	itime := f.svc.itime
	f.svc.itime = func() int64 {
		for began := time.Now(); time.Since(began) < attempt; {
			time.Sleep(time.Millisecond)
		}
		return itime()
	}
	f.start(f.t.Context(), f.robot, NextFilter{}, wait)
	if o := f.next(); contract.CodeOf(o.err) != contract.NoWork {
		t.Fatalf("answer = %v, want no_work", o.err)
	}
	got := f.svc.Metrics.Counts().ClaimNext
	if got.Count != 1 || got.Sum < attempt || got.Sum >= wait/2 {
		t.Errorf("answers = %d in %v, want 1 of at least %v without the wait of %v", got.Count, got.Sum, attempt, wait)
	}
}

func TestAnAbandonedClaimNextIsNotAnAnswer(t *testing.T) {
	f := newWaitFixture(t)
	f.svc.Metrics = metrics.NewRegistry(nil)
	ctx, cancel := context.WithCancel(context.Background())
	f.start(ctx, f.robot, NextFilter{}, longWait)
	f.wantParked(1)
	if n := f.waiters.ParkedClaimNext(); n != 1 {
		t.Errorf("waiting = %d, want 1", n)
	}
	cancel()
	f.next()
	if n := f.svc.Metrics.Counts().ClaimNext.Count; n != 0 {
		t.Errorf("answers = %d, want 0", n)
	}
}

func TestStaleClaimsAndReviewClaimsAreCounted(t *testing.T) {
	f := newStaleFixture(t)
	f.releaser.Metrics = metrics.NewRegistry(nil)
	f.mustClaim(f.robot, f.create(ticket.Ready, "Crashed"), Options{})
	f.run(f.itime + defaultTimeout)
	if n := f.releaser.Metrics.Counts().StaleClaims; n != 0 {
		t.Errorf("stale claims = %d before the timeout, want 0", n)
	}
	f.run(f.itime + defaultTimeout + 1)
	f.run(f.itime + defaultTimeout + 1)
	if n := f.releaser.Metrics.Counts().StaleClaims; n != 1 {
		t.Errorf("stale claims = %d, want 1", n)
	}
	reviewed := f.create(ticket.Review, "Reviewed")
	f.reviewed(reviewed, f.robot, f.other)
	f.exec("UPDATE review_claim SET last_seen_itime = ? WHERE ticket_id = ?", f.itime, reviewed.ID)
	f.run(f.itime + defaultTimeout + 1)
	if n := f.releaser.Metrics.Counts().StaleClaims; n != 2 {
		t.Errorf("stale claims with a review = %d, want 2", n)
	}
}
