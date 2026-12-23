package claim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const ActionStale = "claim.stale"

const StaleBatch = 100

type StaleReleaser struct {
	Metrics *metrics.Registry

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
	released := false
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		found, err := staleClaims(ctx, w.Queries(), now, sql.NullInt64{Int64: ticketID, Valid: true})
		if err != nil || len(found) == 0 {
			return write.Result{}, err
		}
		released = true
		return write.Result{}, releaseStale(w, found[0], now)
	})
	if err == nil && released {
		s.Metrics.StaleClaim()
	}
	return err
}

func (s *StaleReleaser) releaseReview(ctx context.Context, ticketID, now int64) error {
	released := false
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		found, err := staleReviewClaims(ctx, w.Queries(), now, sql.NullInt64{Int64: ticketID, Valid: true})
		if err != nil || len(found) == 0 {
			return write.Result{}, err
		}
		released = true
		return write.Result{}, releaseStaleReview(w, found[0], now)
	})
	if err == nil && released {
		s.Metrics.StaleClaim()
	}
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
	work := ticket.StaleWork{
		BoardID:  c.BoardID,
		TicketID: c.TicketID,
		EpicID:   c.EpicID.Int64,
		Ref:      ticket.Ref(c.BoardKey, c.TicketNumber),
		Approved: c.ApprovedAt.Valid,
		Reason:   staleReason(c.HolderName, now-c.LastSeenItime),
	}
	if err := endSession(w, ticket.Leave{Ref: work.Ref}, c.AgentSessionID, EndStale); err != nil {
		return err
	}
	return returnWork(w, work, ActionStale)
}

func returnWork(w *write.W, work ticket.StaleWork, action string) error {
	if _, err := w.Queries().DeleteClaim(w.Context(), work.TicketID); err != nil {
		return fmt.Errorf("claim: end the claim of %s: %w", work.Ref, err)
	}
	to, err := ticket.ReturnStale(w, work)
	if err != nil {
		return err
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  work.BoardID,
		TicketID: work.TicketID,
		Action:   action,
		Field:    ticket.FieldColumn,
		OldValue: ticket.InProgress,
		NewValue: to,
		Message:  work.Reason,
	})
	if err != nil {
		return err
	}
	event := map[string]any{"id": work.Ref, "ticket_id": work.TicketID, "claim": nil}
	if work.EpicID != 0 {
		event["epic_id"] = work.EpicID
	}
	return w.Event(work.BoardID, write.EntityClaim, work.TicketID, event)
}

func staleReason(holder string, silentMS int64) string {
	return fmt.Sprintf("Previous claim by %s went stale after %d min of no heartbeat", holder, silentMinutes(silentMS))
}

func silentMinutes(silentMS int64) int64 {
	return max(1, silentMS/time.Minute.Milliseconds())
}
