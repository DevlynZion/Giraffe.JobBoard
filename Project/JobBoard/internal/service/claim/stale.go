package claim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const ActionStale = "claim.stale"

const StaleBatch = 100

type StaleReleaser struct {
	store    *store.Store
	pipeline *write.Pipeline
}

func NewStaleReleaser(st *store.Store, p *write.Pipeline) *StaleReleaser {
	return &StaleReleaser{store: st, pipeline: p}
}

func (s *StaleReleaser) Run(ctx context.Context, now int64) (bool, error) {
	var claims []db.ListStaleClaimsRow
	var reviews []db.ListStaleReviewClaimsRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if claims, err = staleClaims(ctx, q, now, sql.NullInt64{}); err != nil {
			return err
		}
		reviews, err = staleReviewClaims(ctx, q, now, sql.NullInt64{})
		return err
	})
	if err != nil {
		return false, err
	}
	var failed error
	for _, c := range claims {
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		if err := s.release(ctx, c.TicketID, now); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	for _, r := range reviews {
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		if err := s.releaseReview(ctx, r.TicketID, now); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return len(claims) == StaleBatch || len(reviews) == StaleBatch, failed
}

func (s *StaleReleaser) release(ctx context.Context, ticketID, now int64) error {
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		found, err := staleClaims(ctx, w.Queries(), now, sql.NullInt64{Int64: ticketID, Valid: true})
		if err != nil || len(found) == 0 {
			return write.Result{}, err
		}
		return write.Result{}, releaseStale(w, found[0], now)
	})
	return err
}

func (s *StaleReleaser) releaseReview(ctx context.Context, ticketID, now int64) error {
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		found, err := staleReviewClaims(ctx, w.Queries(), now, sql.NullInt64{Int64: ticketID, Valid: true})
		if err != nil || len(found) == 0 {
			return write.Result{}, err
		}
		return write.Result{}, releaseStaleReview(w, found[0], now)
	})
	return err
}

func defaultStaleTimeout() (int64, error) {
	def, _ := settings.Lookup(settings.StaleTimeout)
	timeout, ok := def.Default.(int64)
	if !ok {
		return 0, fmt.Errorf("claim: the default of %s is %T, not a number", settings.StaleTimeout, def.Default)
	}
	return timeout, nil
}

func staleReviewClaims(ctx context.Context, q *store.Queries, now int64, ticketID sql.NullInt64) ([]db.ListStaleReviewClaimsRow, error) {
	timeout, err := defaultStaleTimeout()
	if err != nil {
		return nil, err
	}
	found, err := q.ListStaleReviewClaims(ctx, db.ListStaleReviewClaimsParams{NowItime: now, DefaultTimeoutMs: timeout, TicketID: ticketID, MaxRows: StaleBatch})
	if err != nil {
		return nil, fmt.Errorf("claim: list the stale review claims: %w", err)
	}
	return found, nil
}

func staleClaims(ctx context.Context, q *store.Queries, now int64, ticketID sql.NullInt64) ([]db.ListStaleClaimsRow, error) {
	timeout, err := defaultStaleTimeout()
	if err != nil {
		return nil, err
	}
	found, err := q.ListStaleClaims(ctx, db.ListStaleClaimsParams{NowItime: now, DefaultTimeoutMs: timeout, TicketID: ticketID, MaxRows: StaleBatch})
	if err != nil {
		return nil, fmt.Errorf("claim: list the stale claims: %w", err)
	}
	return found, nil
}

func releaseStale(w *write.W, c db.ListStaleClaimsRow, now int64) error {
	ctx, q := w.Context(), w.Queries()
	ref := ticket.Ref(c.BoardKey, c.TicketNumber)
	if _, err := q.DeleteClaim(ctx, c.TicketID); err != nil {
		return fmt.Errorf("claim: end the stale claim of %s: %w", ref, err)
	}
	if c.AgentSessionID.Valid {
		err := q.EndAgentSession(ctx, db.EndAgentSessionParams{
			EndedAt:   sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true},
			EndReason: sql.NullString{String: EndStale, Valid: true},
			ID:        c.AgentSessionID.Int64,
		})
		if err != nil {
			return fmt.Errorf("claim: end the agent session on %s: %w", ref, err)
		}
	}
	reason := staleReason(c.HolderName, now-c.LastSeenItime)
	to, err := ticket.ReturnStale(w, ticket.StaleWork{
		BoardID:  c.BoardID,
		TicketID: c.TicketID,
		EpicID:   c.EpicID.Int64,
		Ref:      ref,
		Approved: c.ApprovedAt.Valid,
		Reason:   reason,
	})
	if err != nil {
		return err
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  c.BoardID,
		TicketID: c.TicketID,
		Action:   ActionStale,
		Field:    ticket.FieldColumn,
		OldValue: ticket.InProgress,
		NewValue: to,
		Message:  reason,
	})
	if err != nil {
		return err
	}
	event := map[string]any{"id": ref, "ticket_id": c.TicketID, "claim": nil}
	if c.EpicID.Valid {
		event["epic_id"] = c.EpicID.Int64
	}
	return w.Event(c.BoardID, write.EntityClaim, c.TicketID, event)
}

func staleReason(holder string, silentMS int64) string {
	return fmt.Sprintf("Previous claim by %s went stale after %d min of no heartbeat", holder, silentMinutes(silentMS))
}

func silentMinutes(silentMS int64) int64 {
	return max(1, silentMS/time.Minute.Milliseconds())
}
