package retention

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	Batch = 1000

	BoardEventAge      = 24 * time.Hour
	BoardEventsKept    = 100_000
	IdempotencyKeyAge  = 24 * time.Hour
	EndedSessionAge    = 30 * 24 * time.Hour
	AfterCredentialEnd = 30 * 24 * time.Hour
)

type Service struct {
	Now func() time.Time

	store    *store.Store
	pipeline *write.Pipeline
	settings *settings.Service
}

type prune func(ctx context.Context, q *store.Queries, before int64) (int64, error)

type table struct {
	name  string
	age   time.Duration
	prune prune
}

func New(st *store.Store, p *write.Pipeline, values *settings.Service) *Service {
	return &Service{Now: time.Now, store: st, pipeline: p, settings: values}
}

func (s *Service) Run(ctx context.Context, _ int64) (bool, error) {
	now := s.Now()
	more, failed := s.pruneBoardEvents(ctx, now)
	for _, t := range tables() {
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		deleted, err := s.pruneTable(ctx, t, now)
		failed = errors.Join(failed, err)
		more = more || deleted == Batch
	}
	deleted, err := s.pruneSecurityEvents(ctx, now)
	return more || deleted == Batch, errors.Join(failed, err)
}

func tables() []table {
	return []table{
		{"idempotency_key", IdempotencyKeyAge, func(ctx context.Context, q *store.Queries, before int64) (int64, error) {
			return q.PruneIdempotencyKeys(ctx, db.PruneIdempotencyKeysParams{BeforeAt: before, MaxRows: Batch})
		}},
		{"agent_session", EndedSessionAge, func(ctx context.Context, q *store.Queries, before int64) (int64, error) {
			return q.PruneAgentSessions(ctx, db.PruneAgentSessionsParams{BeforeAt: sql.NullInt64{Int64: before, Valid: true}, MaxRows: Batch})
		}},
		{"step_up", AfterCredentialEnd, func(ctx context.Context, q *store.Queries, before int64) (int64, error) {
			return q.PruneStepUps(ctx, db.PruneStepUpsParams{BeforeAt: before, MaxRows: Batch})
		}},
		{"cli_signin", AfterCredentialEnd, func(ctx context.Context, q *store.Queries, before int64) (int64, error) {
			return q.PruneCLISignIns(ctx, db.PruneCLISignInsParams{BeforeAt: before, MaxRows: Batch})
		}},
		{"invitation", AfterCredentialEnd, func(ctx context.Context, q *store.Queries, before int64) (int64, error) {
			return q.PruneInvitations(ctx, db.PruneInvitationsParams{BeforeAt: before, MaxRows: Batch})
		}},
		{"web_session", AfterCredentialEnd, func(ctx context.Context, q *store.Queries, before int64) (int64, error) {
			return q.PruneWebSessions(ctx, db.PruneWebSessionsParams{BeforeAt: before, MaxRows: Batch})
		}},
	}
}

func (s *Service) pruneTable(ctx context.Context, t table, now time.Time) (int64, error) {
	deleted, err := s.write(ctx, func(q *store.Queries) (int64, error) {
		return t.prune(ctx, q, now.Add(-t.age).UnixMilli())
	})
	if err != nil {
		return 0, fmt.Errorf("retention: prune %s: %w", t.name, err)
	}
	return deleted, nil
}

func (s *Service) pruneBoardEvents(ctx context.Context, now time.Time) (bool, error) {
	var windows []db.ListBoardEventWindowsRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		windows, err = q.ListBoardEventWindows(ctx, now.Add(-BoardEventAge).UnixMilli())
		return err
	})
	if err != nil {
		return false, fmt.Errorf("retention: read the board event windows: %w", err)
	}
	more := false
	var failed error
	for _, w := range windows {
		until := max(w.ExpiredSeq, w.EventSeq-BoardEventsKept)
		if w.OldestSeq == 0 || w.OldestSeq > until {
			continue
		}
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		deleted, err := s.write(ctx, func(q *store.Queries) (int64, error) {
			return q.PruneBoardEvents(ctx, db.PruneBoardEventsParams{BoardID: w.BoardID, UntilSeq: until, MaxRows: Batch})
		})
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("retention: prune the events of board %d: %w", w.BoardID, err))
		}
		more = more || deleted == Batch
	}
	return more, failed
}

func (s *Service) pruneSecurityEvents(ctx context.Context, now time.Time) (int64, error) {
	age, err := s.settings.Duration(ctx, 0, settings.SecurityLogRetention)
	if err != nil {
		return 0, fmt.Errorf("retention: read %s: %w", settings.SecurityLogRetention, err)
	}
	var deleted int64
	err = s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		var err error
		deleted, err = sec.PruneEvents(ctx, now.Add(-age), Batch)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("retention: prune the security log: %w", err)
	}
	return deleted, nil
}

func (s *Service) write(ctx context.Context, fn func(q *store.Queries) (int64, error)) (int64, error) {
	var deleted int64
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		var err error
		deleted, err = fn(w.Queries())
		return write.Result{}, err
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
