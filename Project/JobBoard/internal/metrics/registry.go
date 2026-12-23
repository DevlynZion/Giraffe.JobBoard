package metrics

import (
	"net/http"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
)

type Class string

const (
	ClassRead        Class = "read"
	ClassWrite       Class = "write"
	ClassLongPoll    Class = "long_poll"
	ClassEventStream Class = "event_stream"
	ClassOther       Class = "other"
)

var classes = []Class{ClassRead, ClassWrite, ClassLongPoll, ClassEventStream, ClassOther}

var answerBounds = []time.Duration{
	5 * time.Millisecond,
	10 * time.Millisecond,
	25 * time.Millisecond,
	50 * time.Millisecond,
	100 * time.Millisecond,
	300 * time.Millisecond,
	time.Second,
	3 * time.Second,
	10 * time.Second,
}

const windowMinutes = 60

type RequestCount struct {
	Class        Class
	Requests     uint64
	ClientErrors uint64
	ServerErrors uint64
}

type Bucket struct {
	UpTo  time.Duration
	Count uint64
}

type AnswerTimes struct {
	Buckets []Bucket
	Count   uint64
	Sum     time.Duration
}

type Counts struct {
	Since               time.Time
	Requests            []RequestCount
	ClaimNext           AnswerTimes
	LostClaimRaces      uint64
	StaleClaims         uint64
	StaleClaimsLastHour uint64
	Enrollments         uint64
	FailedSignIns       uint64
}

type minuteCount struct {
	minute int64
	count  uint64
}

type Registry struct {
	now   func() time.Time
	since time.Time

	mu            sync.Mutex
	requests      map[Class]RequestCount
	answers       []uint64
	answerCount   uint64
	answerSum     time.Duration
	lostRaces     uint64
	stale         uint64
	staleMinutes  [windowMinutes]minuteCount
	enrollments   uint64
	failedSignIns uint64
}

func NewRegistry(now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{now: now, since: now(), requests: map[Class]RequestCount{}, answers: make([]uint64, len(answerBounds))}
}

func (r *Registry) Request(class Class, status int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.requests[class]
	c.Requests++
	switch {
	case status >= http.StatusInternalServerError:
		c.ServerErrors++
	case status >= http.StatusBadRequest:
		c.ClientErrors++
	}
	r.requests[class] = c
}

func (r *Registry) ClaimNextAnswered(took time.Duration) {
	if r == nil {
		return
	}
	took = max(took, 0)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answerCount++
	r.answerSum += took
	for i, bound := range answerBounds {
		if took <= bound {
			r.answers[i]++
			return
		}
	}
}

func (r *Registry) LostClaimRace() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lostRaces++
}

func (r *Registry) StaleClaim() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stale++
	minute := r.minute()
	slot := &r.staleMinutes[minute%windowMinutes]
	if slot.minute != minute {
		*slot = minuteCount{minute: minute}
	}
	slot.count++
}

func (r *Registry) Enrolled() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enrollments++
}

func (r *Registry) SignInFailed() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failedSignIns++
}

func (r *Registry) Counts() Counts {
	if r == nil {
		r = NewRegistry(nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := Counts{
		Since:          r.since,
		ClaimNext:      AnswerTimes{Count: r.answerCount, Sum: r.answerSum},
		LostClaimRaces: r.lostRaces,
		StaleClaims:    r.stale,
		Enrollments:    r.enrollments,
		FailedSignIns:  r.failedSignIns,
	}
	for _, class := range classes {
		c := r.requests[class]
		c.Class = class
		out.Requests = append(out.Requests, c)
	}
	var upTo uint64
	for i, bound := range answerBounds {
		upTo += r.answers[i]
		out.ClaimNext.Buckets = append(out.ClaimNext.Buckets, Bucket{UpTo: bound, Count: upTo})
	}
	now := r.minute()
	for _, slot := range r.staleMinutes {
		if slot.minute <= now && now-slot.minute < windowMinutes {
			out.StaleClaimsLastHour += slot.count
		}
	}
	return out
}

func (r *Registry) minute() int64 {
	return r.now().Unix() / int64(time.Minute/time.Second)
}

type failureCounter struct {
	registry *Registry
	next     auth.FailureRecorder
}

func (r *Registry) CountFailures(next auth.FailureRecorder) auth.FailureRecorder {
	return failureCounter{registry: r, next: next}
}

func (c failureCounter) RecordFailure(source string, at time.Time) {
	c.registry.SignInFailed()
	c.next.RecordFailure(source, at)
}
