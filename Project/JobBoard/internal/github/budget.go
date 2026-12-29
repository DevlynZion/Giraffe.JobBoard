package github

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	headerLimit     = "X-RateLimit-Limit"
	headerRemaining = "X-RateLimit-Remaining"
	headerReset     = "X-RateLimit-Reset"
	headerResource  = "X-RateLimit-Resource"

	resetJitter = time.Minute
)

type rate struct {
	limit     int64
	remaining int64
	reset     time.Time
}

type Budget struct {
	store    *store.Store
	settings *settings.Service
	now      func() time.Time

	mu    sync.Mutex
	rates map[string]rate
}

type headroom struct {
	spare   int64
	room    int64
	allowed bool
}

func newBudget(st *store.Store, values *settings.Service) *Budget {
	return &Budget{store: st, settings: values, now: time.Now, rates: map[string]rate{}}
}

func (b *Budget) AllowScheduled(ctx context.Context) (bool, error) {
	h, err := b.headroom(ctx)
	return h.allowed, err
}

func (b *Budget) headroom(ctx context.Context) (headroom, error) {
	state, err := b.state(ctx)
	if err != nil {
		return headroom{}, err
	}
	now := b.now()
	if state.RetryAfterAt.Int64 > now.UnixMilli() {
		return headroom{}, nil
	}
	if !state.RateRemaining.Valid || state.RateResetAt.Int64 <= now.UnixMilli() {
		return headroom{allowed: true}, nil
	}
	reserve, err := b.settings.Int(ctx, 0, settings.GitHubBudgetReservePct)
	if err != nil {
		return headroom{}, fmt.Errorf("github: read the budget reserve: %w", err)
	}
	limit, remaining := state.RateLimit.Int64, state.RateRemaining.Int64
	h := headroom{spare: remaining*100 - limit*reserve, room: limit * (100 - reserve)}
	h.allowed = remaining > 0 && h.spare >= 0
	return h, nil
}

func (b *Budget) checkRetry(ctx context.Context) error {
	state, err := b.state(ctx)
	if err != nil {
		return err
	}
	if retryAt := time.UnixMilli(state.RetryAfterAt.Int64); retryAt.After(b.now()) {
		return &RateLimitError{RetryAt: retryAt.UTC(), Secondary: true}
	}
	return nil
}

func (b *Budget) state(ctx context.Context) (db.GetGithubStateRow, error) {
	var state db.GetGithubStateRow
	err := b.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		state, err = q.GetGithubState(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return db.GetGithubStateRow{}, fmt.Errorf("github: read the budget: %w", err)
	}
	return state, nil
}

func (b *Budget) record(ctx context.Context, header http.Header) error {
	seen, ok := parseRate(header)
	if !ok {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	resource := header.Get(headerResource)
	if known, ok := b.rates[resource]; ok {
		seen = known.merge(seen)
	}
	b.rates[resource] = seen
	tightest := seen
	for _, other := range b.rates {
		if other.reset.After(b.now()) && other.tighterThan(tightest) {
			tightest = other
		}
	}
	err := b.store.WriteTx(ctx, func(q *store.Queries) error {
		return q.SaveGithubRate(ctx, db.SaveGithubRateParams{
			RateLimit:     sql.NullInt64{Int64: tightest.limit, Valid: true},
			RateRemaining: sql.NullInt64{Int64: tightest.remaining, Valid: true},
			RateResetAt:   sql.NullInt64{Int64: tightest.reset.UnixMilli(), Valid: true},
		})
	})
	if err != nil {
		return fmt.Errorf("github: save the budget: %w", err)
	}
	return nil
}

func (b *Budget) recordRetry(ctx context.Context, at time.Time) error {
	err := b.store.WriteTx(ctx, func(q *store.Queries) error {
		return q.SaveGithubRetryAfter(ctx, sql.NullInt64{Int64: at.UnixMilli(), Valid: true})
	})
	if err != nil {
		return fmt.Errorf("github: save the retry time: %w", err)
	}
	return nil
}

func (b *Budget) forget() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.rates)
}

func (r rate) merge(seen rate) rate {
	if gap := seen.reset.Sub(r.reset); gap > resetJitter {
		return seen
	} else if gap < -resetJitter {
		return r
	}
	if r.remaining < seen.remaining {
		seen.remaining = r.remaining
	}
	return seen
}

func (r rate) tighterThan(other rate) bool {
	return r.remaining*other.limit < other.remaining*r.limit
}

func parseRate(header http.Header) (rate, bool) {
	limit, limitErr := strconv.ParseInt(header.Get(headerLimit), 10, 32)
	remaining, remainingErr := strconv.ParseInt(header.Get(headerRemaining), 10, 32)
	reset, resetErr := strconv.ParseInt(header.Get(headerReset), 10, 64)
	if errors.Join(limitErr, remainingErr, resetErr) != nil || limit <= 0 || remaining < 0 {
		return rate{}, false
	}
	return rate{limit: limit, remaining: remaining, reset: time.Unix(reset, 0)}, true
}
