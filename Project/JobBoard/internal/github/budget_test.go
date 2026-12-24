package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func (f *fixture) wantRate(limit, remaining int64, reset time.Time) {
	f.t.Helper()
	state, err := f.client.Budget.state(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	if state.RateLimit.Int64 != limit || state.RateRemaining.Int64 != remaining || state.RateResetAt.Int64 != reset.UnixMilli() {
		f.t.Errorf("github_state = %+v, want %d of %d until %s", state, remaining, limit, reset)
	}
}

func (f *fixture) wantScheduled(want bool) {
	f.t.Helper()
	if got, err := f.client.Budget.AllowScheduled(context.Background()); err != nil || got != want {
		f.t.Errorf("AllowScheduled = %v, %v, want %v", got, err, want)
	}
}

func (f *fixture) reserve(pct string) {
	f.t.Helper()
	err := f.settings.Set(context.Background(), settings.InstanceScope(), settings.GitHubBudgetReservePct, json.RawMessage(pct), write.Meta{Interface: write.InterfaceCLI})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) spend(limit, remaining int64, reset time.Time, resource string) {
	f.t.Helper()
	f.respond = answerWith(http.StatusOK, `{}`, rateHeaders(limit, remaining, reset, resource)...)
	f.mustGet()
}

func TestEveryAnswerUpdatesTheBudget(t *testing.T) {
	f := newFixture(t)
	reset := f.now.Add(time.Hour)
	for i, status := range []int{http.StatusOK, http.StatusNotModified, http.StatusNotFound, http.StatusBadGateway} {
		remaining := int64(4000 - i)
		f.respond = answerWith(status, "", rateHeaders(5000, remaining, reset, "core")...)
		_ = f.get()
		f.wantRate(5000, remaining, reset)
	}
	f.respond = answerWith(http.StatusOK, `{}`, "X-RateLimit-Limit", "5000")
	f.mustGet()
	f.wantRate(5000, 3997, reset)
	f.respond = answerWith(http.StatusOK, `{"data":{}}`, rateHeaders(5000, 100, reset, "graphql")...)
	if err := f.client.GraphQL(context.Background(), "{x}", nil, nil); err != nil {
		t.Fatal(err)
	}
	f.wantRate(5000, 100, reset)
}

func TestTheTightestResourceIsStored(t *testing.T) {
	f := newFixture(t)
	soon, later := f.now.Add(10*time.Minute), f.now.Add(time.Hour)
	f.spend(5000, 500, soon, "graphql")
	f.spend(5000, 4000, later, "core")
	f.wantRate(5000, 500, soon)
	f.advance(11 * time.Minute)
	f.spend(5000, 3999, later, "core")
	f.wantRate(5000, 3999, later)
}

func TestALateAnswerDoesNotRaiseTheBudget(t *testing.T) {
	f := newFixture(t)
	reset := f.now.Add(time.Hour)
	f.spend(5000, 900, reset, "core")
	f.spend(5000, 901, reset, "core")
	f.wantRate(5000, 900, reset)
	f.spend(5000, 899, reset.Add(-time.Second), "core")
	f.wantRate(5000, 899, reset.Add(-time.Second))
	f.spend(5000, 1, reset.Add(-time.Hour), "core")
	f.wantRate(5000, 899, reset.Add(-time.Second))
	f.spend(5000, 4999, reset.Add(time.Hour), "core")
	f.wantRate(5000, 4999, reset.Add(time.Hour))
}

func TestScheduledWorkPausesBelowTheReserve(t *testing.T) {
	f := newFixture(t)
	reset := f.now.Add(time.Hour)
	f.wantScheduled(true)
	f.spend(5000, 1000, reset, "core")
	f.wantScheduled(true)
	f.spend(5000, 999, reset, "core")
	f.wantScheduled(false)
	f.mustGet()

	restarted := f.newClient(f.client.BaseURL)
	if allowed, err := restarted.Budget.AllowScheduled(context.Background()); err != nil || allowed {
		t.Errorf("after a restart: AllowScheduled = %v, %v, want false", allowed, err)
	}

	f.reserve("10")
	f.wantScheduled(true)
	f.reserve("0")
	f.spend(5000, 1, reset, "core")
	f.wantScheduled(true)
	f.spend(5000, 0, reset, "core")
	f.wantScheduled(false)
	f.advance(time.Hour)
	f.wantScheduled(true)
}

func TestRateLimitAnswers(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reset := now.Add(20 * time.Minute)
	secondary := `{"message":"You have exceeded a secondary rate limit."}`
	for name, tc := range map[string]struct {
		respond   http.HandlerFunc
		wait      time.Duration
		secondary bool
	}{
		"403 with Retry-After":        {answerWith(403, secondary, "Retry-After", "90"), 90 * time.Second, true},
		"429 with Retry-After":        {answerWith(429, ``, "Retry-After", "7"), 7 * time.Second, true},
		"Retry-After as a date":       {answerWith(429, ``, "Retry-After", now.Add(2*time.Minute).Format(http.TimeFormat)), 2 * time.Minute, true},
		"unreadable Retry-After":      {answerWith(429, ``, "Retry-After", "soon"), time.Minute, true},
		"far too long":                {answerWith(429, ``, "Retry-After", "99999999"), 24 * time.Hour, true},
		"secondary without a time":    {answerWith(403, secondary, rateHeaders(5000, 4000, reset, "core")...), time.Minute, true},
		"hourly budget used up":       {answerWith(403, `{"message":"API rate limit exceeded"}`, rateHeaders(5000, 0, reset, "core")...), 20 * time.Minute, false},
		"GraphQL budget used up":      {answerWith(200, `{"errors":[{"type":"RATE_LIMITED","message":"x"}]}`, rateHeaders(5000, 0, reset, "graphql")...), 20 * time.Minute, false},
		"GraphQL secondary limit":     {answerWith(200, `{"errors":[{"message":"You have exceeded a secondary rate limit."}]}`, "Retry-After", "30"), 30 * time.Second, true},
		"GraphQL refused with status": {answerWith(403, secondary, "Retry-After", "30"), 30 * time.Second, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.respond = tc.respond
			err := f.client.GraphQL(context.Background(), "{x}", nil, nil)
			var limit *RateLimitError
			if !errors.As(err, &limit) || !limit.RetryAt.Equal(now.Add(tc.wait)) || limit.Secondary != tc.secondary {
				t.Fatalf("err = %v (%+v), want a retry after %s, secondary %v", err, limit, tc.wait, tc.secondary)
			}
			state, err := f.client.Budget.state(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if state.RetryAfterAt.Valid != tc.secondary || tc.secondary && state.RetryAfterAt.Int64 != now.Add(tc.wait).UnixMilli() {
				t.Errorf("retry_after_at = %+v", state.RetryAfterAt)
			}
			f.wantScheduled(false)
		})
	}
}

func TestAPlainRefusalIsNotARateLimit(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusForbidden, `{"message":"Resource not accessible by integration"}`, rateHeaders(5000, 4000, f.now.Add(time.Hour), "core")...)
	var status *StatusError
	if err := f.get(); !errors.As(err, &status) || status.Status != http.StatusForbidden {
		t.Errorf("err = %v", err)
	}
	f.wantScheduled(true)
}

func TestNoCallIsMadeBeforeTheRetryTime(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusTooManyRequests, ``, "Retry-After", "90")
	_ = f.get()
	f.respond = nil
	sent := len(f.calls)
	f.client = f.newClient(f.client.BaseURL)
	f.advance(89 * time.Second)
	var limit *RateLimitError
	if err := f.get(); !errors.As(err, &limit) || limit.RetryAt.Sub(f.now) != time.Second || len(f.calls) != sent || len(f.mints) != 1 {
		t.Errorf("before the time: %v, %d calls, %d mints", err, len(f.calls)-sent, len(f.mints))
	}
	f.advance(time.Second)
	f.mustGet()
	f.wantScheduled(true)
}

func TestARateLimitWhileMintingIsKept(t *testing.T) {
	f := newFixture(t)
	f.mint = answerWith(http.StatusForbidden, `{"message":"secondary rate limit"}`, "Retry-After", "60")
	var limit *RateLimitError
	if err := f.get(); !errors.As(err, &limit) {
		t.Fatalf("err = %v", err)
	}
	if err := f.get(); !errors.As(err, &limit) || len(f.mints) != 1 {
		t.Errorf("second call: %v, %d mints", err, len(f.mints))
	}
}

func TestAnEarlierRetryTimeDoesNotShortenTheWait(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, wait := range []time.Duration{time.Hour, time.Minute} {
		if err := f.client.Budget.recordRetry(ctx, f.now.Add(wait)); err != nil {
			t.Fatal(err)
		}
	}
	f.advance(30 * time.Minute)
	f.wantScheduled(false)
}
