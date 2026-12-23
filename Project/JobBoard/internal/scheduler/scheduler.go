package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

const TickInterval = time.Second

type ITime = int64

type Clock interface {
	Tick(ctx context.Context, now time.Time) error
	NowITime() int64
	GraceUntilITime() int64
	Maintenance() bool
}

type Job struct {
	Name         string
	Every        time.Duration
	RespectGrace bool
	Run          func(ctx context.Context, now ITime) (more bool, err error)
}

var (
	ErrInvalidJob     = errors.New("scheduler: invalid job")
	ErrDuplicateJob   = errors.New("scheduler: duplicate job name")
	ErrAlreadyStarted = errors.New("scheduler: already started")
)

type entry struct {
	job     Job
	nextDue ITime
	started bool
	more    bool
}

type Scheduler struct {
	Now    func() time.Time
	Ticks  <-chan time.Time
	Logger *slog.Logger

	clock    Clock
	mu       sync.Mutex
	jobs     []*entry
	names    map[string]bool
	stopping bool
	stop     chan struct{}
	done     chan struct{}
}

func New(clock Clock) *Scheduler {
	return &Scheduler{
		Now:    time.Now,
		Logger: slog.Default(),
		clock:  clock,
		names:  map[string]bool{},
	}
}

func (s *Scheduler) Register(job Job) error {
	if job.Name == "" || job.Every < time.Millisecond || job.Run == nil {
		return fmt.Errorf("%w: %q needs a name, an interval of at least 1ms and a run function", ErrInvalidJob, job.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.names[job.Name] {
		return fmt.Errorf("%w: %q", ErrDuplicateJob, job.Name)
	}
	s.names[job.Name] = true
	s.jobs = append(s.jobs, &entry{job: job})
	return nil
}

func (s *Scheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done != nil && !closed(s.done) {
		return ErrAlreadyStarted
	}
	ticks := s.Ticks
	var ticker *time.Ticker
	if ticks == nil {
		ticker = time.NewTicker(TickInterval)
		ticks = ticker.C
	}
	s.stopping = false
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	go s.loop(ctx, ticks, ticker, s.stop, s.done)
	return nil
}

func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.done == nil {
		s.mu.Unlock()
		return nil
	}
	if !s.stopping {
		s.stopping = true
		close(s.stop)
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Scheduler) loop(ctx context.Context, ticks <-chan time.Time, ticker *time.Ticker, stop, done chan struct{}) {
	defer close(done)
	if ticker != nil {
		defer ticker.Stop()
	}
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			s.tick(ctx, stop)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context, stop <-chan struct{}) {
	if err := s.clock.Tick(ctx, s.Now()); err != nil {
		s.Logger.Error("scheduler: clock tick failed", "error", err)
	}
	if s.clock.Maintenance() {
		return
	}
	s.mu.Lock()
	jobs := append([]*entry(nil), s.jobs...)
	s.mu.Unlock()
	for _, e := range jobs {
		if stopped(ctx, stop) {
			return
		}
		now := s.clock.NowITime()
		if !e.due(now) {
			continue
		}
		if e.job.RespectGrace && s.gated(now) {
			continue
		}
		more, err := s.runJob(ctx, e.job, now)
		if err != nil {
			s.Logger.Error("scheduler: job failed", "job", e.job.Name, "error", err)
			more = false
		}
		e.finish(now, more)
	}
}

func (s *Scheduler) gated(now ITime) bool {
	return now < s.clock.GraceUntilITime()
}

func (s *Scheduler) runJob(ctx context.Context, job Job, now ITime) (more bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			s.Logger.Error("scheduler: job panicked", "job", job.Name, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			more = false
			err = nil
		}
	}()
	return job.Run(ctx, now)
}

func (e *entry) due(now ITime) bool {
	return !e.started || e.more || now >= e.nextDue
}

func (e *entry) finish(now ITime, more bool) {
	e.started = true
	e.more = more
	if !more {
		e.nextDue = now + e.job.Every.Milliseconds()
	}
}

func stopped(ctx context.Context, stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
