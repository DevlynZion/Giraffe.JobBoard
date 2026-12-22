package claim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	EndStale        = "stale"
	EndSessionEnded = "session_ended"
)

const FieldReason = "reason"

type Session struct {
	ID         string
	Ticket     string
	Kind       string
	LastSeenAt time.Time
	EndedAt    time.Time
	EndReason  string
}

func (s Session) Active() bool {
	return s.EndedAt.IsZero()
}

type Heartbeat struct {
	Interval     time.Duration
	StaleTimeout time.Duration
}

type Sessions struct {
	store    *store.Store
	pipeline *write.Pipeline
	itime    func() int64
}

func NewSessions(st *store.Store, p *write.Pipeline, itime func() int64) *Sessions {
	return &Sessions{store: st, pipeline: p, itime: itime}
}

func (s *Sessions) State(ctx context.Context, p auth.Principal, id string) (Session, error) {
	var out Session
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		row, err := ownSession(ctx, q, p, id)
		out = sessionOf(row)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return out, nil
}

func (s *Sessions) Heartbeat(ctx context.Context, p auth.Principal, id string) (Heartbeat, error) {
	itime := s.itime()
	var out Heartbeat
	err := s.write(ctx, p, id, func(w *write.W, row db.GetAgentSessionRow) error {
		if row.EndedAt.Valid {
			return endedError(row.EndReason.String)
		}
		if err := touchSession(w, row, itime); err != nil {
			return err
		}
		interval, err := setting[int64](w, 0, settings.HeartbeatInterval)
		if err != nil {
			return err
		}
		timeout, err := setting[int64](w, row.BoardID, settings.StaleTimeout)
		if err != nil {
			return err
		}
		out = Heartbeat{Interval: time.Duration(interval) * time.Millisecond, StaleTimeout: time.Duration(timeout) * time.Millisecond}
		return nil
	})
	if err != nil {
		return Heartbeat{}, err
	}
	return out, nil
}

func (s *Sessions) End(ctx context.Context, p auth.Principal, id, reason string) (Session, error) {
	if reason != EndSessionEnded {
		return Session{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldReason, Reason: "must be " + EndSessionEnded})
	}
	var out Session
	err := s.write(ctx, p, id, func(w *write.W, row db.GetAgentSessionRow) error {
		if !row.EndedAt.Valid {
			row.EndedAt = sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true}
			row.EndReason = sql.NullString{String: reason, Valid: true}
			err := w.Queries().EndAgentSession(w.Context(), db.EndAgentSessionParams{EndedAt: row.EndedAt, EndReason: row.EndReason, ID: row.ID})
			if err != nil {
				return fmt.Errorf("claim: end the agent session: %w", err)
			}
		}
		out = sessionOf(row)
		return nil
	})
	if err != nil {
		return Session{}, err
	}
	return out, nil
}

func (s *Sessions) write(ctx context.Context, p auth.Principal, id string, fn func(w *write.W, row db.GetAgentSessionRow) error) error {
	meta := write.Meta{ActorID: p.AccountID, TokenID: p.TokenID, Interface: write.InterfaceHelper}
	_, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		row, err := ownSession(w.Context(), w.Queries(), p, id)
		if err != nil {
			return write.Result{}, err
		}
		return write.Result{}, fn(w, row)
	})
	return err
}

func ownSession(ctx context.Context, q *store.Queries, p auth.Principal, id string) (db.GetAgentSessionRow, error) {
	if p.AccountID == 0 {
		return db.GetAgentSessionRow{}, errs.ErrIdentityNotResolved
	}
	row, err := q.GetAgentSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.GetAgentSessionRow{}, errs.With(errs.ErrNotFound, errs.Details{Reason: "no such agent session"})
	}
	if err != nil {
		return db.GetAgentSessionRow{}, fmt.Errorf("claim: read the agent session: %w", err)
	}
	if row.AccountID != p.AccountID {
		return db.GetAgentSessionRow{}, errs.With(errs.ErrForbidden, errs.Details{Reason: "the agent session belongs to another account"})
	}
	return row, nil
}

func touchSession(w *write.W, row db.GetAgentSessionRow, itime int64) error {
	at := sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true}
	session := sql.NullInt64{Int64: row.ID, Valid: true}
	var touched int64
	var err error
	if row.Kind == KindReview {
		touched, err = w.Queries().TouchSessionReviewClaim(w.Context(), db.TouchSessionReviewClaimParams{Itime: itime, SeenAt: at, TicketID: row.TicketID, AgentSessionID: session})
	} else {
		touched, err = w.Queries().TouchSessionClaim(w.Context(), db.TouchSessionClaimParams{Itime: itime, SeenAt: at, TicketID: row.TicketID, AgentSessionID: session})
	}
	if err != nil {
		return fmt.Errorf("claim: record the heartbeat: %w", err)
	}
	if touched == 0 {
		return errs.With(errs.ErrNotFound, errs.Details{Reason: "the agent session no longer holds a claim"})
	}
	return nil
}

func endedError(reason string) error {
	details := errs.Details{EndReason: reason, Reason: "the agent session ended: " + reason}
	switch reason {
	case EndTakenOver:
		return errs.With(errs.ErrTakenOver, details)
	case EndStale:
		return errs.With(errs.ErrStale, details)
	}
	return errs.With(errs.ErrNotFound, details)
}

func sessionOf(row db.GetAgentSessionRow) Session {
	out := Session{ID: row.PublicID, Ticket: ticket.Ref(row.BoardKey, row.TicketNumber), Kind: row.Kind, EndReason: row.EndReason.String}
	seen := row.ClaimSeenAt
	if row.Kind == KindReview {
		seen = row.ReviewSeenAt
	}
	if seen.Valid {
		out.LastSeenAt = time.UnixMilli(seen.Int64).UTC()
	}
	if row.EndedAt.Valid {
		out.EndedAt = time.UnixMilli(row.EndedAt.Int64).UTC()
	}
	return out
}
