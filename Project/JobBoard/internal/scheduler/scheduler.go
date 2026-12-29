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
	Background   bool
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
	running *background
}

type background struct {
	since  ITime
	cancel context.CancelFunc
	more   chan bool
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
	defer s.stopBackground()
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
	jobs := s.entries()
	if s.clock.Maintenance() {
		cancelBackground(jobs)
		return
	}
	for _, e := range jobs {
		if stopped(ctx, stop) {
			return
		}
		if e.busy() {
			continue
		}
		now := s.clock.NowITime()
		if !e.due(now) {
			continue
		}
		if e.job.RespectGrace && s.gated(now) {
			continue
		}
		if e.job.Background {
			s.startBackground(ctx, e, now)
			continue
		}
		e.finish(now, s.attempt(ctx, e.job, now))
	}
}

func (s *Scheduler) entries() []*entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*entry(nil), s.jobs...)
}

func (s *Scheduler) startBackground(ctx context.Context, e *entry, now ITime) {
	ctx, cancel := context.WithCancel(ctx)
	run := &background{since: now, cancel: cancel, more: make(chan bool, 1)}
	e.running = run
	go func() {
		defer cancel()
		run.more <- s.attempt(ctx, e.job, now)
	}()
}

func cancelBackground(jobs []*entry) {
	for _, e := range jobs {
		if e.running != nil {
			e.running.cancel()
		}
	}
}

func (s *Scheduler) stopBackground() {
	jobs := s.entries()
	cancelBackground(jobs)
	for _, e := range jobs {
		if e.running != nil {
			e.collect(<-e.running.more)
		}
	}
}

func (s *Scheduler) attempt(ctx context.Context, job Job, now ITime) (more bool) {
	more, err := s.runJob(ctx, job, now)
	switch {
	case err == nil:
		return more
	case job.Background && ctx.Err() != nil:
		s.Logger.Debug("scheduler: job stopped", "job", job.Name, "error", err)
	default:
		s.Logger.Error("scheduler: job failed", "job", job.Name, "error", err)
	}
	return false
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

func (e *entry) busy() bool {
	if e.running == nil {
		return false
	}
	select {
	case more := <-e.running.more:
		e.collect(more)
		return false
	default:
		return true
	}
}

func (e *entry) collect(more bool) {
	since := e.running.since
	e.running = nil
	e.finish(since, more)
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
