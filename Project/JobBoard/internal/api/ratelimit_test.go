package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)}
}

func limiterAt(c *fakeClock, limits RateLimits) *RateLimiter {
	l := NewRateLimiter(limits)
	l.Now = c.Now
	return l
}

func retryAfter(t *testing.T, err error) time.Duration {
	t.Helper()
	if contract.CodeOf(err) != contract.RateLimited {
		t.Fatalf("error = %v, want rate_limited", err)
	}
	d, ok := errs.DetailsOf(err)
	if !ok || d.RetryAfter <= 0 {
		t.Fatalf("error %v has no retry time", err)
	}
	return d.RetryAfter
}

func TestProfileRateLimits(t *testing.T) {
	solo := ProfileRateLimits("solo")
	if solo != (RateLimits{PerAccount: RateLimit{PerSecond: 50, Burst: 100}, Global: RateLimit{PerSecond: 500, Burst: 500}}) {
		t.Fatalf("solo = %+v", solo)
	}
	team := ProfileRateLimits(" Team ")
	if team != (RateLimits{PerAccount: RateLimit{PerSecond: 10, Burst: 30}, Global: RateLimit{PerSecond: 2000, Burst: 2000}}) {
		t.Fatalf("team = %+v", team)
	}
	if ProfileRateLimits("") != SoloRateLimits() {
		t.Fatal("an unknown profile does not get the Solo limits")
	}
}

func TestSettingsOverrideRateLimits(t *testing.T) {
	got := SoloRateLimits().WithPerMinute(600, 1200)
	want := RateLimits{PerAccount: RateLimit{PerSecond: 10, Burst: 20}, Global: RateLimit{PerSecond: 20, Burst: 20}}
	if got != want {
		t.Fatalf("override = %+v, want %+v", got, want)
	}
	if SoloRateLimits().WithPerMinute(3000, 30000) != SoloRateLimits() {
		t.Fatal("the Solo setting defaults do not give the Solo limits")
	}
	if TeamRateLimits().WithPerMinute(600, 120000) != TeamRateLimits() {
		t.Fatal("the Team setting defaults do not give the Team limits")
	}
	if SoloRateLimits().WithPerMinute(0, 0) != SoloRateLimits() {
		t.Fatal("absent settings changed the limits")
	}
	if got := SoloRateLimits().WithPerMinute(1, 0).PerAccount.Burst; got != 1 {
		t.Fatalf("burst for 1 per minute = %v, want 1", got)
	}
}

func TestAccountBucketRefillsWithTime(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	for i := range 100 {
		if err := l.Allow(1); err != nil {
			t.Fatalf("request %d in the burst: %v", i+1, err)
		}
	}
	wait := retryAfter(t, l.Allow(1))
	if wait != 20*time.Millisecond {
		t.Fatalf("retry after = %v, want 20ms", wait)
	}
	if err := l.Allow(2); err != nil {
		t.Fatalf("another account was limited: %v", err)
	}
	c.advance(19 * time.Millisecond)
	retryAfter(t, l.Allow(1))
	c.advance(time.Millisecond)
	if err := l.Allow(1); err != nil {
		t.Fatalf("after the refill: %v", err)
	}
	retryAfter(t, l.Allow(1))
	c.advance(time.Hour)
	for i := range 100 {
		if err := l.Allow(1); err != nil {
			t.Fatalf("bucket did not refill to the burst, request %d: %v", i+1, err)
		}
	}
	retryAfter(t, l.Allow(1))
}

func TestGlobalLimitCoversAllAccounts(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, RateLimits{PerAccount: RateLimit{PerSecond: 1, Burst: 2}, Global: RateLimit{PerSecond: 2, Burst: 3}})
	for _, id := range []int64{1, 2, 3} {
		if err := l.Allow(id); err != nil {
			t.Fatalf("account %d: %v", id, err)
		}
	}
	err := l.Allow(4)
	if wait := retryAfter(t, err); wait != 500*time.Millisecond {
		t.Fatalf("retry after = %v, want 500ms", wait)
	}
	d, _ := errs.DetailsOf(err)
	if d.Reason != "too many requests to this instance" {
		t.Fatalf("reason = %q", d.Reason)
	}
	c.advance(500 * time.Millisecond)
	if err := l.Allow(1); err != nil {
		t.Fatalf("account 1 lost its token to a global refusal: %v", err)
	}
	c.advance(500 * time.Millisecond)
	if err := l.Allow(1); err != nil {
		t.Fatalf("account 1 after refill: %v", err)
	}
	retryAfter(t, l.Allow(1))
}

func failTimes(l *RateLimiter, source string, c *fakeClock, n int) {
	for range n {
		l.RecordFailure(source, c.Now())
	}
}

func TestFailedAuthLocksOutTheSource(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	failTimes(l, "192.0.2.1", c, AuthFailureLimit-1)
	if err := l.CheckSource("192.0.2.1"); err != nil {
		t.Fatalf("locked out after %d failures: %v", AuthFailureLimit-1, err)
	}
	failTimes(l, "192.0.2.1", c, 1)
	if wait := retryAfter(t, l.CheckSource("192.0.2.1")); wait != time.Minute {
		t.Fatalf("first lockout = %v, want 1m", wait)
	}
	if err := l.CheckSource("192.0.2.2"); err != nil {
		t.Fatalf("another address was locked out: %v", err)
	}
	c.advance(time.Minute)
	if err := l.CheckSource("192.0.2.1"); err != nil {
		t.Fatalf("still locked out after the lockout: %v", err)
	}
}

func TestFailuresOutsideTheWindowDoNotCount(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	failTimes(l, "192.0.2.1", c, AuthFailureLimit-1)
	c.advance(AuthFailureWindow)
	failTimes(l, "192.0.2.1", c, AuthFailureLimit-1)
	if err := l.CheckSource("192.0.2.1"); err != nil {
		t.Fatalf("failures from an earlier minute counted: %v", err)
	}
}

func TestFailedAuthLockoutGrowsToFifteenMinutes(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		failTimes(l, "192.0.2.1", c, AuthFailureLimit)
		if got := retryAfter(t, l.CheckSource("192.0.2.1")); got != want {
			t.Fatalf("lockout = %v, want %v", got, want)
		}
		c.advance(want)
	}
	c.advance(AuthLockoutMax)
	failTimes(l, "192.0.2.1", c, AuthFailureLimit)
	if got := retryAfter(t, l.CheckSource("192.0.2.1")); got != time.Minute {
		t.Fatalf("lockout after a quiet period = %v, want 1m", got)
	}
}

func TestFailuresDuringLockoutDoNotExtendIt(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	failTimes(l, "192.0.2.1", c, AuthFailureLimit)
	c.advance(30 * time.Second)
	failTimes(l, "192.0.2.1", c, 3*AuthFailureLimit)
	if got := retryAfter(t, l.CheckSource("192.0.2.1")); got != 30*time.Second {
		t.Fatalf("lockout = %v, want 30s", got)
	}
}

func TestIdleStateIsPruned(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	for i := range maxTrackedRateState {
		_ = l.Allow(int64(i + 1))
		l.RecordFailure(strconv.Itoa(i), c.Now())
	}
	c.advance(AuthLockoutMax)
	_ = l.Allow(-1)
	l.RecordFailure("new", c.Now())
	if len(l.accounts) != 1 || len(l.sources) != 1 {
		t.Fatalf("after pruning: %d accounts, %d sources", len(l.accounts), len(l.sources))
	}
}

func limitedHandler(t *testing.T, l *RateLimiter, authn Authenticator) *Handler {
	t.Helper()
	h, _ := newTestHandler(t, whoamiRoute, func(r *Router) {
		r.LongPoll(http.MethodPost, APIPrefix+"/test/wait", func(w http.ResponseWriter, _ *http.Request) {
			WriteActed(w, http.StatusOK, "done", "alice")
		})
	})
	h.authn = authn
	h.limit = l
	return h
}

func TestRateLimitedResponse(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, RateLimits{PerAccount: RateLimit{PerSecond: 0.4, Burst: 1}, Global: RateLimit{PerSecond: 100, Burst: 100}})
	h := limitedHandler(t, l, allowAll{})
	if rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("first request: %d %s", rec.Code, rec.Body.String())
	}
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "3" {
		t.Fatalf("status %d Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	e := decodeErr(t, rec)
	if e.Error.Code != string(contract.RateLimited) {
		t.Fatalf("code = %s", e.Error.Code)
	}
	if e.Error.Details["retry_after_ms"] != float64(2500) || e.Error.Details["retry_after_seconds"] != float64(3) {
		t.Fatalf("details = %v", e.Error.Details)
	}
}

func TestPublicRoutesAreNotLimited(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, RateLimits{PerAccount: RateLimit{PerSecond: 1, Burst: 1}, Global: RateLimit{PerSecond: 1, Burst: 1}})
	h := limitedHandler(t, l, allowAll{})
	for range 3 {
		if rec := do(t, h, http.MethodGet, APIPrefix+"/openapi.json", nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("openapi: %d", rec.Code)
		}
	}
}

func TestLongPollCostsOneToken(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, RateLimits{PerAccount: RateLimit{PerSecond: 1, Burst: 2}, Global: RateLimit{PerSecond: 100, Burst: 100}})
	h := limitedHandler(t, l, allowAll{})
	if rec := do(t, h, http.MethodPost, APIPrefix+"/test/wait", nil, withKey()); rec.Code != http.StatusOK {
		t.Fatalf("long poll: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("request after the long poll: %d", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request: %d", rec.Code)
	}
}

func TestLimitAppliesAfterAuthentication(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, RateLimits{PerAccount: RateLimit{PerSecond: 1, Burst: 1}, Global: RateLimit{PerSecond: 100, Burst: 100}})
	v := &fakeVerifier{err: errs.ErrIdentityNotResolved}
	h := limitedHandler(t, l, NewTokenAuthenticator(v))
	for range 3 {
		rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Bearer jbt_x"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated request: %d", rec.Code)
		}
	}
	if len(l.accounts) != 0 {
		t.Fatalf("unauthenticated requests took account tokens: %v", l.accounts)
	}
}

type recordingVerifier struct {
	failures auth.FailureRecorder
	now      func() time.Time
}

func (v recordingVerifier) Authenticate(_ context.Context, p token.Presented) (auth.Principal, error) {
	switch p.Token {
	case "jbt_good":
		return auth.Principal{AccountID: 1, Name: "alice"}, nil
	case "jbt_internal":
		return auth.Principal{}, errors.New("database is gone")
	}
	v.failures.RecordFailure(p.SourceIP, v.now())
	if p.Token == "jbt_disabled" {
		return auth.Principal{}, errs.ErrAccountDisabled
	}
	return auth.Principal{}, errs.ErrIdentityNotResolved
}

func lockedOutHandler(t *testing.T, limits RateLimits) (*Handler, *RateLimiter, *fakeClock) {
	t.Helper()
	c := newFakeClock()
	l := limiterAt(c, limits)
	h := limitedHandler(t, l, NewTokenAuthenticator(recordingVerifier{failures: l, now: c.Now}))
	for i := range AuthFailureLimit {
		if rec := callWhoami(t, h, "Bearer jbt_bad"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i+1, rec.Code)
		}
	}
	if err := l.CheckSource("192.0.2.1"); !errors.Is(err, errs.ErrRateLimited) {
		t.Fatalf("source not locked out: %v", err)
	}
	return h, l, c
}

func callWhoami(t *testing.T, h *Handler, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{}
	if authorization != "" {
		headers[HeaderAuthorization] = authorization
	}
	return do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, headers)
}

func wantLockout(t *testing.T, rec *httptest.ResponseRecorder, retryAfter string, retryAfterMs float64) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != retryAfter {
		t.Fatalf("locked-out source: %d Retry-After %q, want 429 Retry-After %q", rec.Code, rec.Header().Get("Retry-After"), retryAfter)
	}
	e := decodeErr(t, rec)
	if e.Error.Code != string(contract.RateLimited) || e.Error.Details["retry_after_ms"] != retryAfterMs {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestLockedOutSourceWithAValidTokenGoesThrough(t *testing.T) {
	h, _, _ := lockedOutHandler(t, SoloRateLimits())
	for i := range 3 {
		if rec := callWhoami(t, h, "Bearer jbt_good"); rec.Code != http.StatusOK {
			t.Fatalf("valid request %d during the lockout: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
}

func TestLockedOutSourceWithFailedAuthenticationGetsRateLimited(t *testing.T) {
	cases := []struct {
		name          string
		authorization string
	}{
		{"bad token", "Bearer jbt_bad"},
		{"disabled account", "Bearer jbt_disabled"},
		{"no authorization", ""},
		{"malformed authorization", "Basic jbt_bad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, c := lockedOutHandler(t, SoloRateLimits())
			c.advance(15 * time.Second)
			wantLockout(t, callWhoami(t, h, tc.authorization), "45", 45000)
		})
	}
}

func TestInternalAuthenticationErrorIsNotHiddenByTheLockout(t *testing.T) {
	h, _, _ := lockedOutHandler(t, SoloRateLimits())
	if rec := callWhoami(t, h, "Bearer jbt_internal"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("internal error during the lockout: %d %s", rec.Code, rec.Body.String())
	}
}

func TestFailuresDuringTheLockoutDoNotExtendIt(t *testing.T) {
	h, _, c := lockedOutHandler(t, SoloRateLimits())
	for range 2 * AuthFailureLimit {
		wantLockout(t, callWhoami(t, h, "Bearer jbt_bad"), "60", 60000)
	}
	c.advance(AuthLockout)
	for i := range AuthFailureLimit - 1 {
		if rec := callWhoami(t, h, "Bearer jbt_bad"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d after the lockout: %d", i+1, rec.Code)
		}
	}
}

func TestValidRequestDuringTheLockoutTakesAnAccountToken(t *testing.T) {
	h, l, _ := lockedOutHandler(t, RateLimits{PerAccount: RateLimit{PerSecond: 0.5, Burst: 1}, Global: RateLimit{PerSecond: 100, Burst: 100}})
	if rec := callWhoami(t, h, "Bearer jbt_good"); rec.Code != http.StatusOK {
		t.Fatalf("valid request during the lockout: %d", rec.Code)
	}
	if _, ok := l.accounts[1]; !ok {
		t.Fatal("the valid request took no account token")
	}
	rec := callWhoami(t, h, "Bearer jbt_good")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("second valid request: %d Retry-After %q, want the account limit", rec.Code, rec.Header().Get("Retry-After"))
	}
	if reason := decodeErr(t, rec).Error.Details["reason"]; reason != "too many requests for this account" {
		t.Fatalf("reason = %v", reason)
	}
}

func TestTokenServiceFailuresReachTheLimiter(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	svc := token.NewService(st, func() int64 { return 1 })
	svc.Logger = quietLogger()
	svc.Now = c.Now
	svc.Failures = l
	h := limitedHandler(t, l, NewTokenAuthenticator(svc))
	for range AuthFailureLimit {
		do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Bearer jbt_unknown"})
	}
	err = l.CheckSource("192.0.2.1")
	if !errors.Is(err, errs.ErrRateLimited) {
		t.Fatalf("source not locked out: %v", err)
	}
}

func TestServerGetsADefaultLimiter(t *testing.T) {
	s, err := New(Options{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h, ok := s.http.Handler.(*Handler)
	if !ok || h.limit == nil || h.limit.Limits() != SoloRateLimits() {
		t.Fatal("the server has no Solo rate limiter")
	}
}
