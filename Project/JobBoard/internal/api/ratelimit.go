package api

import (
	"strings"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
)

const (
	AuthFailureLimit    = 10
	AuthFailureWindow   = time.Minute
	AuthLockout         = time.Minute
	AuthLockoutMax      = 15 * time.Minute
	maxTrackedRateState = 4096
	signInsPerMinute    = 10
)

var signInLimit = RateLimit{PerSecond: signInsPerMinute / 60.0, Burst: signInsPerMinute}

type RateLimit struct {
	PerSecond float64
	Burst     float64
}

type RateLimits struct {
	PerAccount RateLimit
	Global     RateLimit
}

func SoloRateLimits() RateLimits {
	return RateLimits{
		PerAccount: RateLimit{PerSecond: 50, Burst: 100},
		Global:     RateLimit{PerSecond: 500, Burst: 500},
	}
}

func TeamRateLimits() RateLimits {
	return RateLimits{
		PerAccount: RateLimit{PerSecond: 10, Burst: 30},
		Global:     RateLimit{PerSecond: 2000, Burst: 2000},
	}
}

func ProfileRateLimits(profile string) RateLimits {
	if strings.EqualFold(strings.TrimSpace(profile), instance.ProfileTeam) {
		return TeamRateLimits()
	}
	return SoloRateLimits()
}

func (l RateLimits) WithPerMinute(perAccount, global int64) RateLimits {
	l.PerAccount = l.PerAccount.withPerMinute(perAccount)
	l.Global = l.Global.withPerMinute(global)
	return l
}

func (r RateLimit) withPerMinute(n int64) RateLimit {
	if n <= 0 {
		return r
	}
	rate := float64(n) / 60
	burst := rate
	if r.PerSecond > 0 {
		burst = r.Burst * rate / r.PerSecond
	}
	return RateLimit{PerSecond: rate, Burst: max(burst, 1)}
}

type bucket struct {
	tokens float64
	last   time.Time
}

func (b *bucket) refill(lim RateLimit, now time.Time) {
	if b.last.IsZero() {
		b.tokens = lim.Burst
		b.last = now
		return
	}
	if now.After(b.last) {
		b.tokens = min(lim.Burst, b.tokens+now.Sub(b.last).Seconds()*lim.PerSecond)
		b.last = now
	}
}

func (b *bucket) wait(lim RateLimit) time.Duration {
	if b.tokens >= 1 {
		return 0
	}
	if lim.PerSecond <= 0 {
		return AuthLockoutMax
	}
	return max(time.Duration((1-b.tokens)/lim.PerSecond*float64(time.Second)), time.Millisecond)
}

func (b *bucket) full(lim RateLimit, now time.Time) bool {
	return b.tokens+now.Sub(b.last).Seconds()*lim.PerSecond >= lim.Burst
}

type sourceFailures struct {
	windowStart time.Time
	count       int
	lockedUntil time.Time
	strikes     int
}

func (s *sourceFailures) idle(now time.Time) bool {
	return now.Sub(s.windowStart) >= AuthFailureWindow && now.Sub(s.lockedUntil) >= AuthLockoutMax
}

type RateLimiter struct {
	Now func() time.Time

	mu       sync.Mutex
	limits   RateLimits
	global   bucket
	accounts map[int64]*bucket
	sources  map[string]*sourceFailures
	signIns  map[string]*bucket
}

func NewRateLimiter(limits RateLimits) *RateLimiter {
	return &RateLimiter{
		Now:      time.Now,
		limits:   limits,
		accounts: map[int64]*bucket{},
		sources:  map[string]*sourceFailures{},
		signIns:  map[string]*bucket{},
	}
}

func (l *RateLimiter) Limits() RateLimits {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limits
}

func (l *RateLimiter) Allow(accountID int64) error {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	acct, ok := l.accounts[accountID]
	if !ok {
		l.pruneAccounts(now)
		acct = &bucket{}
		l.accounts[accountID] = acct
	}
	acct.refill(l.limits.PerAccount, now)
	l.global.refill(l.limits.Global, now)
	if wait := acct.wait(l.limits.PerAccount); wait > 0 {
		return rateLimited(wait, "too many requests for this account")
	}
	if wait := l.global.wait(l.limits.Global); wait > 0 {
		return rateLimited(wait, "too many requests to this instance")
	}
	acct.tokens--
	l.global.tokens--
	return nil
}

func (l *RateLimiter) AllowSignIn(source string) error {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.signIns[source]
	if !ok {
		l.pruneSignIns(now)
		b = &bucket{}
		l.signIns[source] = b
	}
	b.refill(signInLimit, now)
	l.global.refill(l.limits.Global, now)
	if wait := b.wait(signInLimit); wait > 0 {
		return rateLimited(wait, "too many CLI sign-ins started from this address")
	}
	if wait := l.global.wait(l.limits.Global); wait > 0 {
		return rateLimited(wait, "too many requests to this instance")
	}
	b.tokens--
	l.global.tokens--
	return nil
}

func (l *RateLimiter) RecordFailure(source string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sources[source]
	if !ok {
		l.pruneSources(at)
		s = &sourceFailures{}
		l.sources[source] = s
	}
	if at.Before(s.lockedUntil) {
		return
	}
	if s.count == 0 || at.Sub(s.windowStart) >= AuthFailureWindow {
		s.windowStart = at
		s.count = 0
	}
	s.count++
	if s.count < AuthFailureLimit {
		return
	}
	if s.strikes > 0 && at.Sub(s.lockedUntil) >= AuthLockoutMax {
		s.strikes = 0
	}
	s.strikes++
	s.lockedUntil = at.Add(lockoutFor(s.strikes))
	s.count = 0
}

func (l *RateLimiter) CheckSource(source string) error {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sources[source]
	if !ok || !now.Before(s.lockedUntil) {
		return nil
	}
	return rateLimited(s.lockedUntil.Sub(now), "too many failed authentication attempts from this address")
}

func lockoutFor(strikes int) time.Duration {
	d := AuthLockout
	for i := 1; i < strikes && d < AuthLockoutMax; i++ {
		d *= 2
	}
	return min(d, AuthLockoutMax)
}

func (l *RateLimiter) pruneAccounts(now time.Time) {
	if len(l.accounts) < maxTrackedRateState {
		return
	}
	for id, b := range l.accounts {
		if b.full(l.limits.PerAccount, now) {
			delete(l.accounts, id)
		}
	}
}

func (l *RateLimiter) pruneSignIns(now time.Time) {
	if len(l.signIns) < maxTrackedRateState {
		return
	}
	for src, b := range l.signIns {
		if b.full(signInLimit, now) {
			delete(l.signIns, src)
		}
	}
}

func (l *RateLimiter) pruneSources(now time.Time) {
	if len(l.sources) < maxTrackedRateState {
		return
	}
	for src, s := range l.sources {
		if s.idle(now) {
			delete(l.sources, src)
		}
	}
}

func rateLimited(wait time.Duration, reason string) error {
	return errs.With(errs.ErrRateLimited, errs.Details{RetryAfter: wait, Reason: reason})
}
