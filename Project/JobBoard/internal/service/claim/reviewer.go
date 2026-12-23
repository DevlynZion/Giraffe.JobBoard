package claim

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionReviewClaim = "review.claim"
	ActionReviewStale = "review.stale"
)

func (s *Service) Write(ctx context.Context, a ticket.Actor, fn func(w *write.W, itime int64) (Claimed, error)) (Claimed, error) {
	return commit(ctx, s, a, fn)
}

func (s *Service) WaitForReview(ctx context.Context, p auth.Principal, boardKey string, wait time.Duration, try func() (Claimed, error)) (Claimed, error) {
	c, _, err := s.await(ctx, p, boardKey, wait, (*events.Waiters).JoinReviews, try)
	return c, err
}

func (s *Service) StartReview(w *write.W, p auth.Principal, ref string, opts Options, itime int64) (Claimed, error) {
	o, t, err := s.open(w, p, ref)
	if err != nil {
		return Claimed{}, err
	}
	inst, err := w.Queries().GetInstance(w.Context())
	if err != nil {
		return Claimed{}, fmt.Errorf("claim: read the instance: %w", err)
	}
	out, session, err := startSession(w, p, t, KindReview, opts)
	if err != nil {
		return Claimed{}, err
	}
	now := w.Now()
	err = w.Queries().InsertReviewClaim(w.Context(), db.InsertReviewClaimParams{
		TicketID:       t.ID,
		BoardID:        t.BoardID,
		AccountID:      p.AccountID,
		AgentSessionID: session,
		Epoch:          inst.Epoch,
		ClaimedAt:      now.UnixMilli(),
		LastSeenItime:  sql.NullInt64{Int64: itime, Valid: true},
		LastSeenAt:     sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
	})
	if err != nil {
		return Claimed{}, fmt.Errorf("claim: claim the review of %s: %w", t.Ref, err)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  t.BoardID,
		TicketID: t.ID,
		Action:   ActionReviewClaim,
		NewValue: holder{Kind: KindReview, Holder: p.Name},
		Message:  fmt.Sprintf("%s started reviewing %s", p.Name, t.Ref),
	})
	if err != nil {
		return Claimed{}, err
	}
	event := map[string]any{
		"id":        t.Ref,
		"ticket_id": t.ID,
		"review_claim": map[string]any{
			"kind":       KindReview,
			"holder":     p.Name,
			"claimed_at": now.UTC().Format(time.RFC3339Nano),
		},
	}
	if t.Epic != nil {
		event["epic_id"] = t.Epic.ID
	}
	if err := w.Event(t.BoardID, write.EntityClaim, t.ID, event); err != nil {
		return Claimed{}, err
	}
	out.Ticket, err = o.Load()
	return out, err
}

func endApprovedReview(w *write.W, l ticket.Leave) error {
	event := map[string]any{"id": l.Ref, "ticket_id": l.TicketID}
	if err := endReviewClaim(w, l, event); err != nil {
		return err
	}
	if l.EpicID != 0 {
		event["epic_id"] = l.EpicID
	}
	return w.Event(l.BoardID, write.EntityClaim, l.TicketID, event)
}

func releaseStaleReview(w *write.W, r db.ListStaleReviewClaimsRow, now int64) error {
	ref := ticket.Ref(r.BoardKey, r.TicketNumber)
	if err := endSession(w, ticket.Leave{Ref: ref}, r.AgentSessionID, EndStale); err != nil {
		return err
	}
	return dropReview(w, ticket.Leave{BoardID: r.BoardID, TicketID: r.TicketID, EpicID: r.EpicID.Int64, Ref: ref}, r.HolderName, ActionReviewStale,
		fmt.Sprintf("The review claim of %s went stale after %d min of no heartbeat", r.HolderName, silentMinutes(now-r.LastSeenItime)))
}

func dropReview(w *write.W, l ticket.Leave, reviewer, action, message string) error {
	if _, err := w.Queries().DeleteReviewClaim(w.Context(), l.TicketID); err != nil {
		return fmt.Errorf("claim: end the review claim of %s: %w", l.Ref, err)
	}
	err := w.Activity(write.ActivityEntry{
		BoardID:  l.BoardID,
		TicketID: l.TicketID,
		Action:   action,
		OldValue: holder{Kind: KindReview, Holder: reviewer},
		Message:  message,
	})
	if err != nil {
		return err
	}
	event := map[string]any{"id": l.Ref, "ticket_id": l.TicketID, "review_claim": nil}
	if l.EpicID != 0 {
		event["epic_id"] = l.EpicID
	}
	return w.Event(l.BoardID, write.EntityClaim, l.TicketID, event)
}
