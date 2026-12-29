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
	enrollsPerMinute    = 30
	syncsPerMinute      = 10
)

var (
	signInLimit = RateLimit{PerSecond: signInsPerMinute / 60.0, Burst: signInsPerMinute}
	enrollLimit = RateLimit{PerSecond: enrollsPerMinute / 60.0, Burst: enrollsPerMinute}
	syncLimit   = RateLimit{PerSecond: syncsPerMinute / 60.0, Burst: syncsPerMinute}
)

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
	enrolls  map[string]*bucket
	syncs    map[int64]*bucket
}

func NewRateLimiter(limits RateLimits) *RateLimiter {
	return &RateLimiter{
		Now:      time.Now,
		limits:   limits,
		accounts: map[int64]*bucket{},
		sources:  map[string]*sourceFailures{},
		signIns:  map[string]*bucket{},
		enrolls:  map[string]*bucket{},
		syncs:    map[int64]*bucket{},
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
		pruneBuckets(l.accounts, l.limits.PerAccount, now)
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
	return l.allowSource(l.signIns, signInLimit, source, "too many CLI sign-ins started from this address")
}

func (l *RateLimiter) AllowEnrollment(source string) error {
	return l.allowSource(l.enrolls, enrollLimit, source, "too many enrollments from this address")
}

func (l *RateLimiter) AllowPullRequestSync(accountID int64) error {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.syncs[accountID]
	if !ok {
		pruneBuckets(l.syncs, syncLimit, now)
		b = &bucket{}
		l.syncs[accountID] = b
	}
	b.refill(syncLimit, now)
	if wait := b.wait(syncLimit); wait > 0 {
		return rateLimited(wait, "too many pull request syncs for this account")
	}
	b.tokens--
	return nil
}

func (l *RateLimiter) allowSource(buckets map[string]*bucket, limit RateLimit, source, reason string) error {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := buckets[source]
	if !ok {
		pruneBuckets(buckets, limit, now)
		b = &bucket{}
		buckets[source] = b
	}
	b.refill(limit, now)
	l.global.refill(l.limits.Global, now)
	if wait := b.wait(limit); wait > 0 {
		return rateLimited(wait, reason)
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

func pruneBuckets[K comparable](buckets map[K]*bucket, limit RateLimit, now time.Time) {
	if len(buckets) < maxTrackedRateState {
		return
	}
	for key, b := range buckets {
		if b.full(limit, now) {
			delete(buckets, key)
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
