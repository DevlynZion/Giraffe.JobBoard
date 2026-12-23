package claim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const ActionResume = "claim.resume"

const FieldOnlyMine = "only_mine"

var errNoLongerSignedIn = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "the caller's account, token or web session stopped being valid while it waited for work"})

type NextFilter struct {
	Epic     string
	OnlyMine bool
}

type queue struct {
	principal auth.Principal
	board     ticket.BoardRef
	params    db.ListNextTicketsParams
}

func (s *Service) ClaimNext(ctx context.Context, a ticket.Actor, boardKey string, filter NextFilter, opts Options) (Claimed, error) {
	opts, err := opts.Clean()
	if err != nil {
		return Claimed{}, err
	}
	return commit(ctx, s, a, func(w *write.W, itime int64) (Claimed, error) {
		p := a.Principal
		nq, err := openQueue(w.Context(), w.Queries(), p, boardKey, filter)
		if err != nil {
			return Claimed{}, err
		}
		returned, err := nq.returned(w.Context(), w.Queries(), 1)
		if err != nil {
			return Claimed{}, err
		}
		if len(returned) > 0 {
			return s.resume(w, p, ticket.Ref(nq.board.Key, returned[0].Number), opts, itime)
		}
		if p.Kind != auth.KindHuman {
			if err := CheckLimit(w, p, nq.board); err != nil {
				return Claimed{}, err
			}
		}
		waiting, err := nq.waiting(w.Context(), w.Queries(), 1)
		if err != nil {
			return Claimed{}, err
		}
		if len(waiting) == 0 {
			return Claimed{}, errs.With(errs.ErrNoWork, errs.Details{Reason: fmt.Sprintf("no ticket on board %s is ready for %s", nq.board.Key, p.Name)})
		}
		o, t, err := s.open(w, p, ticket.Ref(nq.board.Key, waiting[0].Number))
		if err != nil {
			return Claimed{}, err
		}
		return take(w, o, p, t, opts, itime)
	})
}

func (s *Service) WaitWith(waiters *events.Waiters) {
	s.waiters = waiters
}

func (s *Service) BoundWait(ctx context.Context, waitMS int64) (time.Duration, error) {
	if waitMS <= 0 || s.waiters == nil {
		return 0, nil
	}
	var limit int64
	err := s.tickets.Read(ctx, func(q *store.Queries) error {
		var err error
		limit, err = resolve[int64](ctx, q, 0, settings.ClaimNextMaxWait)
		return err
	})
	if err != nil {
		return 0, err
	}
	return time.Duration(min(waitMS, limit)) * time.Millisecond, nil
}

func (s *Service) ClaimNextWait(ctx context.Context, a ticket.Actor, boardKey string, filter NextFilter, opts Options, wait time.Duration) (Claimed, error) {
	started := time.Now()
	c, parked, err := s.await(ctx, a.Principal, boardKey, wait, (*events.Waiters).Join, func() (Claimed, error) {
		return s.ClaimNext(ctx, a, boardKey, filter, opts)
	})
	if ctx.Err() == nil {
		s.Metrics.ClaimNextAnswered(time.Since(started) - parked)
	}
	return c, err
}

func (s *Service) await(ctx context.Context, p auth.Principal, boardKey string, wait time.Duration, join func(ws *events.Waiters, boardID, accountID int64) *events.Waiter, try func() (Claimed, error)) (c Claimed, parked time.Duration, err error) {
	if wait <= 0 || s.waiters == nil || p.AccountID == 0 {
		c, err = try()
		return c, 0, err
	}
	var board ticket.BoardRef
	err = s.tickets.Read(ctx, func(q *store.Queries) error {
		var err error
		board, err = ticket.FindBoard(ctx, q, p.AccountID, boardKey)
		return err
	})
	if err != nil {
		return Claimed{}, 0, err
	}
	waiting, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	waiter := join(s.waiters, board.ID, p.AccountID)
	defer waiter.Leave()
	for {
		c, err := try()
		if !errors.Is(err, errs.ErrNoWork) {
			return c, parked, err
		}
		parkedAt := time.Now()
		woken := waiter.Park(waiting)
		parked += time.Since(parkedAt)
		if !woken {
			return c, parked, err
		}
		if err := s.checkStillAllowed(ctx, p); err != nil {
			return Claimed{}, parked, err
		}
	}
}

func (s *Service) checkStillAllowed(ctx context.Context, p auth.Principal) error {
	return s.tickets.Read(ctx, func(q *store.Queries) error {
		active, err := q.CallerStillSignedIn(ctx, db.CallerStillSignedInParams{AccountID: p.AccountID, TokenID: p.TokenID, SessionID: p.SessionID, Now: time.Now().UnixMilli()})
		if err != nil {
			return fmt.Errorf("claim: check the sign-in of %s: %w", p.Name, err)
		}
		if active == 0 {
			return errNoLongerSignedIn
		}
		return instance.CheckWritable(ctx, q)
	})
}

func (s *Service) Next(ctx context.Context, p auth.Principal, boardKey string, filter NextFilter, n int) ([]ticket.ListedTicket, error) {
	if p.AccountID == 0 {
		return nil, errs.ErrIdentityNotResolved
	}
	if _, err := (ticket.Page{Limit: n}).RowLimit(); err != nil {
		return nil, err
	}
	var out []ticket.ListedTicket
	err := s.tickets.Read(ctx, func(q *store.Queries) error {
		nq, err := openQueue(ctx, q, p, boardKey, filter)
		if err != nil {
			return err
		}
		limit := int64(n)
		if limit == 0 {
			if limit, err = resolve[int64](ctx, q, 0, settings.NextPreviewSize); err != nil {
				return err
			}
		}
		returned, err := nq.returned(ctx, q, limit)
		if err != nil {
			return err
		}
		waiting, err := nq.waiting(ctx, q, limit-int64(len(returned)))
		if err != nil {
			return err
		}
		ids := make([]int64, 0, len(returned)+len(waiting))
		for _, row := range returned {
			ids = append(ids, row.ID)
		}
		for _, row := range waiting {
			ids = append(ids, row.ID)
		}
		out, err = ticket.ListByID(ctx, q, nq.board, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func openQueue(ctx context.Context, q *store.Queries, p auth.Principal, boardKey string, filter NextFilter) (queue, error) {
	b, err := ticket.FindBoard(ctx, q, p.AccountID, boardKey)
	if err != nil {
		return queue{}, err
	}
	if err := authz.Can(ctx, p, authz.Claim, authz.Target{Member: true}); err != nil {
		return queue{}, err
	}
	epic, err := ticket.FindEpicID(ctx, q, b, filter.Epic)
	if err != nil {
		return queue{}, err
	}
	product, err := q.GetAgentProduct(ctx, p.AccountID)
	if err != nil {
		return queue{}, fmt.Errorf("claim: read the AI agent of %s: %w", p.Name, err)
	}
	flagged := true
	if p.Kind != auth.KindHuman {
		if flagged, err = resolve[bool](ctx, q, b.ID, settings.AllowAgentStaleTakeover); err != nil {
			return queue{}, err
		}
	}
	return queue{principal: p, board: b, params: db.ListNextTicketsParams{
		AgentProductID:   product.Int64,
		BoardID:          b.ID,
		EpicID:           epic,
		OnlyMine:         flag(filter.OnlyMine),
		MayTakeOverStale: flag(flagged),
	}}, nil
}

func (nq queue) returned(ctx context.Context, q *store.Queries, limit int64) ([]db.ListReturnedTicketsRow, error) {
	if nq.principal.Kind == auth.KindHuman {
		return nil, nil
	}
	rows, err := q.ListReturnedTickets(ctx, db.ListReturnedTicketsParams{AccountID: nq.principal.AccountID, BoardID: nq.board.ID, MaxRows: limit})
	if err != nil {
		return nil, fmt.Errorf("claim: find the tickets returned to %s: %w", nq.principal.Name, err)
	}
	return rows, nil
}

func (nq queue) waiting(ctx context.Context, q *store.Queries, limit int64) ([]db.ListNextTicketsRow, error) {
	nq.params.MaxRows = limit
	rows, err := q.ListNextTickets(ctx, nq.params)
	if err != nil {
		return nil, fmt.Errorf("claim: find the next ticket on %s: %w", nq.board.Key, err)
	}
	return rows, nil
}

func flag(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func (s *Service) resume(w *write.W, p auth.Principal, ref string, opts Options, itime int64) (Claimed, error) {
	o, t, err := s.open(w, p, ref)
	if err != nil {
		return Claimed{}, err
	}
	if err := o.RecordBranch(opts.Branch); err != nil {
		return Claimed{}, err
	}
	out, session, err := startSession(w, p, t, KindClaim, opts)
	if err != nil {
		return Claimed{}, err
	}
	resumed, err := w.Queries().ResumeClaim(w.Context(), db.ResumeClaimParams{
		AgentSessionID: session,
		LastSeenItime:  sql.NullInt64{Int64: itime, Valid: true},
		LastSeenAt:     sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true},
		TicketID:       t.ID,
	})
	if err != nil {
		return Claimed{}, fmt.Errorf("claim: resume %s: %w", t.Ref, err)
	}
	if resumed != 1 || t.Claim == nil {
		return Claimed{}, fmt.Errorf("claim: resume %s: the claim is gone", t.Ref)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  t.BoardID,
		TicketID: t.ID,
		Action:   ActionResume,
		Message:  fmt.Sprintf("%s resumed %s, which was sent back for changes", p.Name, t.Ref),
	})
	if err != nil {
		return Claimed{}, err
	}
	if err := claimEvent(w, p, t, t.Claim.ClaimedAt); err != nil {
		return Claimed{}, err
	}
	return finish(o, t, opts, out)
}
