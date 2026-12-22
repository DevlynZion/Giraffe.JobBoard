package claim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionHold   = "claim.review_hold"
	ActionReturn = "claim.return"
)

func (s *Service) Change(ctx context.Context, a ticket.Actor, id string, fn func(w *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (ticket.Ticket, error)) (ticket.Ticket, error) {
	return change(ctx, s, a, id, fn)
}

func CheckBlocked(t ticket.Ticket) error {
	if !t.Blocked() {
		return nil
	}
	return blocked(t)
}

func holdForReview(w *write.W, l ticket.Leave) error {
	h, err := w.Queries().GetClaimHolder(w.Context(), l.TicketID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("claim: read the claim of %s: %w", l.Ref, err)
	}
	if err := endSession(w, l, h.AgentSessionID, EndReview); err != nil {
		return err
	}
	now := w.Now()
	held, err := w.Queries().HoldClaimForReview(w.Context(), db.HoldClaimForReviewParams{ClaimedAt: now.UnixMilli(), TicketID: l.TicketID})
	if err != nil {
		return fmt.Errorf("claim: hold %s for review: %w", l.Ref, err)
	}
	if held != 1 {
		return fmt.Errorf("claim: hold %s for review: it has no claim", l.Ref)
	}
	message := fmt.Sprintf("The claim of %s on %s became a review hold", h.Name, l.Ref)
	return recordKind(w, l, ActionHold, h.Name, KindClaim, KindReviewHold, message, map[string]any{})
}

func returnToAuthor(w *write.W, l ticket.Leave) error {
	event := map[string]any{}
	if err := endReviewClaim(w, l, event); err != nil {
		return err
	}
	h, err := w.Queries().GetClaimHolder(w.Context(), l.TicketID)
	if err != nil {
		return fmt.Errorf("claim: read the review hold of %s: %w", l.Ref, err)
	}
	now := w.Now()
	params := db.ReturnClaimToAuthorParams{ClaimedAt: now.UnixMilli(), TicketID: l.TicketID}
	if h.AccountKind != string(auth.KindHuman) {
		params.LastSeenItime = sql.NullInt64{Int64: l.Itime, Valid: true}
		params.LastSeenAt = sql.NullInt64{Int64: now.UnixMilli(), Valid: true}
	}
	returned, err := w.Queries().ReturnClaimToAuthor(w.Context(), params)
	if err != nil {
		return fmt.Errorf("claim: return %s to %s: %w", l.Ref, h.Name, err)
	}
	if returned != 1 {
		return fmt.Errorf("claim: return %s to %s: it has no review hold", l.Ref, h.Name)
	}
	message := fmt.Sprintf("The review hold of %s on %s became a claim again", h.Name, l.Ref)
	return recordKind(w, l, ActionReturn, h.Name, KindReviewHold, KindClaim, message, event)
}

func recordKind(w *write.W, l ticket.Leave, action, name, from, to, message string, event map[string]any) error {
	err := w.Activity(write.ActivityEntry{
		BoardID:  l.BoardID,
		TicketID: l.TicketID,
		Action:   action,
		OldValue: holder{Kind: from, Holder: name},
		NewValue: holder{Kind: to, Holder: name},
		Message:  message,
	})
	if err != nil {
		return err
	}
	event["id"], event["ticket_id"] = l.Ref, l.TicketID
	event["claim"] = map[string]any{
		"kind":       to,
		"holder":     name,
		"claimed_at": w.Now().UTC().Format(time.RFC3339Nano),
	}
	if l.EpicID != 0 {
		event["epic_id"] = l.EpicID
	}
	return w.Event(l.BoardID, write.EntityClaim, l.TicketID, event)
}

func endReviewClaim(w *write.W, l ticket.Leave, event map[string]any) error {
	r, err := w.Queries().DeleteReviewClaim(w.Context(), l.TicketID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("claim: end the review claim of %s: %w", l.Ref, err)
	}
	event["review_claim"] = nil
	return endHold(w, l, KindReview, r.AccountID, r.AgentSessionID)
}

func endSession(w *write.W, l ticket.Leave, session sql.NullInt64, reason string) error {
	if !session.Valid {
		return nil
	}
	err := w.Queries().EndAgentSession(w.Context(), db.EndAgentSessionParams{
		EndedAt:   sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true},
		EndReason: sql.NullString{String: reason, Valid: true},
		ID:        session.Int64,
	})
	if err != nil {
		return fmt.Errorf("claim: end the agent session on %s: %w", l.Ref, err)
	}
	return nil
}
