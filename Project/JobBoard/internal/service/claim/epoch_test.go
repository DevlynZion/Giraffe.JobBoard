package claim

import (
	"context"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func (f *fixture) newEpoch(epoch int64) {
	f.t.Helper()
	_, err := write.New(f.st, func() time.Time { return start }).Do(context.Background(), write.Meta{Interface: write.InterfaceCLI}, func(w *write.W) (write.Result, error) {
		return write.Result{}, EndForNewEpoch(w, epoch)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestANewEpochEndsClaimsAndKeepsReviewHolds(t *testing.T) {
	f := newFixture(t)
	byAgent, byHuman, unapproved, review := f.create(ticket.Ready, "Agent"), f.create(ticket.Ready, "Human"), f.create(ticket.Ready, "Edited"), f.create(ticket.Review, "Review")
	c := f.mustClaim(f.robot, byAgent, Options{})
	f.mustClaim(f.bob, byHuman, Options{})
	edited := f.mustClaim(f.other, unapproved, Options{})
	title := "Title nobody approved"
	f.edit(f.other, unapproved, ticket.Patch{Title: &title})
	reviewSession := f.reviewed(review, f.robot, f.other)

	f.newEpoch(4)

	for _, want := range []struct {
		tk     ticket.Ticket
		column ticket.Column
		holder string
	}{{byAgent, ticket.Ready, "robot"}, {byHuman, ticket.Ready, "bob"}, {unapproved, ticket.Backlog, "other"}} {
		got := f.show(want.tk)
		reason := "Instance restored from a backup, which ended the claim of " + want.holder
		if got.Column != want.column || got.Claim != nil || !got.Attention || got.AttentionReason != reason {
			t.Errorf("%s = column %s, claim %+v, attention %v %q; want %s with the attention flag", got.Ref, got.Column, got.Claim, got.Attention, got.AttentionReason, want.column)
		}
		if n := f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = 'claim.release' AND message = ? AND actor_id IS NULL`, got.ID, reason); n != 1 {
			t.Errorf("%s has %d history entries about the restore, want 1", got.Ref, n)
		}
	}
	for _, session := range []string{c.SessionID, edited.SessionID, reviewSession} {
		f.wantEnded(session, EndEpoch)
	}
	got := f.show(review)
	if got.Column != ticket.Review || got.Attention || got.Reviewer != nil || got.Claim == nil || got.Claim.Holder != "robot" || got.Claim.Kind != KindReviewHold {
		t.Errorf("ticket in review = column %s, attention %v, claim %+v, reviewer %+v", got.Column, got.Attention, got.Claim, got.Reviewer)
	}
	if ev := f.lastEvent("claim", review); ev["review_claim"] != nil || ev["id"] != review.Ref {
		t.Errorf("claim event = %v", ev)
	}
	if n := f.count(`SELECT COUNT(*) FROM claim WHERE kind = 'review_hold' AND epoch = 4`); n != 1 {
		t.Errorf("%d review holds are in the new epoch, want 1", n)
	}
	_, err := NewSessions(f.st, write.New(f.st, nil), func() int64 { return f.itime }).Heartbeat(context.Background(), f.robot, c.SessionID)
	if d := wantCode(t, err, contract.NotFound); d.EndReason != EndEpoch {
		t.Errorf("heartbeat after the restore names %q, want %q", d.EndReason, EndEpoch)
	}
	if again := f.mustClaim(f.other, byAgent, Options{}); again.Ticket.Attention {
		t.Error("claiming the ticket again left the attention flag")
	}
	f.wantTakenOverFrom(byAgent, 0)
}
