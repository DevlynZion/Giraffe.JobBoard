package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
)

var _ Clock = (*instance.Service)(nil)

type fakeClock struct {
	mu          sync.Mutex
	itime       int64
	graceUntil  int64
	maintenance bool
	tickErr     error
	ticks       int
}

func (c *fakeClock) Tick(_ context.Context, _ time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ticks++
	if c.tickErr != nil {
		return c.tickErr
	}
	if !c.maintenance {
		c.itime += TickInterval.Milliseconds()
	}
	return nil
}

func (c *fakeClock) NowITime() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.itime
}

func (c *fakeClock) GraceUntilITime() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.graceUntil
}

func (c *fakeClock) Maintenance() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maintenance
}

func (c *fakeClock) setMaintenance(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maintenance = on
}

type recorder struct {
	mu   sync.Mutex
	runs []ITime
}

func (r *recorder) add(now ITime) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, now)
}

func (r *recorder) got() []ITime {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ITime(nil), r.runs...)
}

func newTestScheduler(t *testing.T, clock Clock) (*Scheduler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	s := New(clock)
	s.Now = func() time.Time { return time.UnixMilli(0) }
	s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	return s, &logs
}

func recordingJob(name string, every time.Duration, grace bool, r *recorder) Job {
	return Job{Name: name, Every: every, RespectGrace: grace, Run: func(_ context.Context, now ITime) (bool, error) {
		r.add(now)
		return false, nil
	}}
}

func runTicks(s *Scheduler, n int) {
	stop := make(chan struct{})
	for range n {
		s.tick(context.Background(), stop)
	}
}

func equalRuns(t *testing.T, name string, got, want []ITime) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s runs = %v, want %v", name, got, want)
	}
}

func mustRegister(t *testing.T, s *Scheduler, job Job) {
	t.Helper()
	if err := s.Register(job); err != nil {
		t.Fatalf("Register(%q): %v", job.Name, err)
	}
}

func TestJobsRunAtTheirIntervalOnTheInstanceClock(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	var every3, every1 recorder
	mustRegister(t, s, recordingJob("every3", 3*time.Second, false, &every3))
	mustRegister(t, s, recordingJob("every1", time.Second, false, &every1))

	runTicks(s, 10)

	equalRuns(t, "every3", every3.got(), []ITime{1000, 4000, 7000, 10000})
	equalRuns(t, "every1", every1.got(), []ITime{1000, 2000, 3000, 4000, 5000, 6000, 7000, 8000, 9000, 10000})
	if clock.ticks != 10 {
		t.Fatalf("clock ticks = %d, want 10", clock.ticks)
	}
}

func TestIntervalDoesNotPassWhileTheInstanceClockStands(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	var r recorder
	mustRegister(t, s, recordingJob("backup", 2*time.Second, false, &r))

	runTicks(s, 1)
	clock.setMaintenance(true)
	runTicks(s, 5)
	clock.setMaintenance(false)
	runTicks(s, 2)

	equalRuns(t, "backup", r.got(), []ITime{1000, 3000})
}

func TestGraceRespectingJobsSkipDuringGrace(t *testing.T) {
	clock := &fakeClock{graceUntil: 3000}
	s, _ := newTestScheduler(t, clock)
	var gated, free recorder
	mustRegister(t, s, recordingJob("stale-claims", 2*time.Second, true, &gated))
	mustRegister(t, s, recordingJob("prune", 2*time.Second, false, &free))

	runTicks(s, 6)

	equalRuns(t, "stale-claims", gated.got(), []ITime{3000, 5000})
	equalRuns(t, "prune", free.got(), []ITime{1000, 3000, 5000})
}

func TestGraceRespectingJobsSkipInMaintenance(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	var gated, free recorder
	mustRegister(t, s, recordingJob("auto-close", time.Second, true, &gated))
	mustRegister(t, s, recordingJob("pr-sync", time.Second, false, &free))

	runTicks(s, 1)
	clock.setMaintenance(true)
	runTicks(s, 3)
	clock.setMaintenance(false)
	runTicks(s, 1)

	equalRuns(t, "auto-close", gated.got(), []ITime{1000, 2000})
	equalRuns(t, "pr-sync", free.got(), []ITime{1000, 2000})
}

func TestNoJobRunsInMaintenanceEvenWhenDueFirstTime(t *testing.T) {
	clock := &fakeClock{maintenance: true}
	s, _ := newTestScheduler(t, clock)
	var gated, free recorder
	mustRegister(t, s, recordingJob("idle-disable", time.Minute, true, &gated))
	mustRegister(t, s, recordingJob("purge", time.Minute, false, &free))

	runTicks(s, 3)

	equalRuns(t, "idle-disable", gated.got(), nil)
	equalRuns(t, "purge", free.got(), nil)
}

func TestMoreRerunsOnTheNextTickThenWaitsTheInterval(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	var r recorder
	batches := 0
	mustRegister(t, s, Job{Name: "purge", Every: 5 * time.Second, Run: func(_ context.Context, now ITime) (bool, error) {
		r.add(now)
		batches++
		return batches%3 != 0, nil
	}})

	runTicks(s, 10)

	equalRuns(t, "purge", r.got(), []ITime{1000, 2000, 3000, 8000, 9000, 10000})
}

func TestAJobWithMoreWorkStopsInMaintenance(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	var r recorder
	mustRegister(t, s, Job{Name: "purge", Every: time.Minute, Run: func(_ context.Context, now ITime) (bool, error) {
		r.add(now)
		return true, nil
	}})

	runTicks(s, 1)
	clock.setMaintenance(true)
	runTicks(s, 3)
	clock.setMaintenance(false)
	runTicks(s, 1)

	equalRuns(t, "purge", r.got(), []ITime{1000, 2000})
}

func TestMoreDuringGraceWaitsForGraceToEnd(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	var r recorder
	calls := 0
	mustRegister(t, s, Job{Name: "stale-claims", Every: time.Minute, RespectGrace: true, Run: func(_ context.Context, now ITime) (bool, error) {
		r.add(now)
		calls++
		return calls == 1, nil
	}})

	runTicks(s, 1)
	clock.setMaintenance(true)
	runTicks(s, 2)
	clock.setMaintenance(false)
	runTicks(s, 1)

	equalRuns(t, "stale-claims", r.got(), []ITime{1000, 2000})
}

func TestErrorsAreLoggedAndDoNotStopOtherJobs(t *testing.T) {
	clock := &fakeClock{}
	s, logs := newTestScheduler(t, clock)
	var failing, after recorder
	mustRegister(t, s, Job{Name: "failing", Every: 2 * time.Second, Run: func(_ context.Context, now ITime) (bool, error) {
		failing.add(now)
		return true, errors.New("disk full")
	}})
	mustRegister(t, s, recordingJob("after", time.Second, false, &after))

	runTicks(s, 4)

	equalRuns(t, "failing", failing.got(), []ITime{1000, 3000})
	equalRuns(t, "after", after.got(), []ITime{1000, 2000, 3000, 4000})
	if !strings.Contains(logs.String(), "job=failing") || !strings.Contains(logs.String(), "disk full") {
		t.Fatalf("log does not name the failing job and its error:\n%s", logs.String())
	}
}

func TestPanicsAreRecoveredAndLogged(t *testing.T) {
	clock := &fakeClock{}
	s, logs := newTestScheduler(t, clock)
	var panicking, after recorder
	mustRegister(t, s, Job{Name: "panicking", Every: 2 * time.Second, Run: func(_ context.Context, now ITime) (bool, error) {
		panicking.add(now)
		panic("boom")
	}})
	mustRegister(t, s, recordingJob("after", time.Second, false, &after))

	runTicks(s, 4)

	equalRuns(t, "panicking", panicking.got(), []ITime{1000, 3000})
	equalRuns(t, "after", after.got(), []ITime{1000, 2000, 3000, 4000})
	if !strings.Contains(logs.String(), "job=panicking") || !strings.Contains(logs.String(), "boom") {
		t.Fatalf("log does not name the panicking job:\n%s", logs.String())
	}
}

func TestClockTickErrorIsLoggedAndJobsStillRun(t *testing.T) {
	clock := &fakeClock{tickErr: errors.New("database is locked")}
	s, logs := newTestScheduler(t, clock)
	var r recorder
	mustRegister(t, s, recordingJob("pr-sync", time.Second, false, &r))

	runTicks(s, 1)

	equalRuns(t, "pr-sync", r.got(), []ITime{0})
	if !strings.Contains(logs.String(), "database is locked") {
		t.Fatalf("clock error not logged:\n%s", logs.String())
	}
}

func TestRegisterRejectsInvalidAndDuplicateJobs(t *testing.T) {
	s, _ := newTestScheduler(t, &fakeClock{})
	run := func(context.Context, ITime) (bool, error) { return false, nil }
	for _, job := range []Job{
		{Every: time.Second, Run: run},
		{Name: "no-interval", Run: run},
		{Name: "negative", Every: -time.Second, Run: run},
		{Name: "sub-millisecond", Every: time.Microsecond, Run: run},
		{Name: "no-run", Every: time.Second},
	} {
		if err := s.Register(job); !errors.Is(err, ErrInvalidJob) {
			t.Fatalf("Register(%+v) = %v, want ErrInvalidJob", job.Name, err)
		}
	}
	mustRegister(t, s, Job{Name: "backup", Every: time.Second, Run: run})
	if err := s.Register(Job{Name: "backup", Every: time.Second, Run: run}); !errors.Is(err, ErrDuplicateJob) {
		t.Fatalf("duplicate Register = %v, want ErrDuplicateJob", err)
	}
}

func TestStartTicksFromTheTickSource(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	ticks := make(chan time.Time)
	s.Ticks = ticks
	ran := make(chan ITime, 4)
	mustRegister(t, s, Job{Name: "sync", Every: time.Second, Run: func(_ context.Context, now ITime) (bool, error) {
		ran <- now
		return false, nil
	}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := s.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start = %v, want ErrAlreadyStarted", err)
	}

	ticks <- time.UnixMilli(1000)
	ticks <- time.UnixMilli(2000)
	for _, want := range []ITime{1000, 2000} {
		select {
		case got := <-ran:
			if got != want {
				t.Fatalf("run at %d, want %d", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("job did not run")
		}
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestStopWaitsForTheRunningJob(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	ticks := make(chan time.Time)
	s.Ticks = ticks
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var next recorder
	mustRegister(t, s, Job{Name: "backup", Every: time.Second, Run: func(ctx context.Context, _ ITime) (bool, error) {
		close(started)
		<-release
		close(finished)
		return false, ctx.Err()
	}})
	mustRegister(t, s, recordingJob("after", time.Second, false, &next))
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	ticks <- time.UnixMilli(1000)
	<-started

	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(context.Background()) }()
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned %v before the running job finished", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after the job finished")
	}
	select {
	case <-finished:
	default:
		t.Fatal("Stop returned before the job finished")
	}
	equalRuns(t, "after", next.got(), nil)
}

func TestStopGivesUpWhenItsContextEnds(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	ticks := make(chan time.Time)
	s.Ticks = ticks
	started := make(chan struct{})
	release := make(chan struct{})
	mustRegister(t, s, Job{Name: "backup", Every: time.Second, Run: func(context.Context, ITime) (bool, error) {
		close(started)
		<-release
		return false, nil
	}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	ticks <- time.UnixMilli(1000)
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop = %v, want DeadlineExceeded", err)
	}
	close(release)
}

func TestStartUsesARealTickerByDefault(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	ran := make(chan struct{}, 1)
	mustRegister(t, s, Job{Name: "sync", Every: time.Second, Run: func(context.Context, ITime) (bool, error) {
		select {
		case ran <- struct{}{}:
		default:
		}
		return false, nil
	}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not run on the default ticker")
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestStartRefusesWhileAnUnfinishedLoopRuns(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	ticks := make(chan time.Time)
	s.Ticks = ticks
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	mustRegister(t, s, Job{Name: "backup", Every: time.Second, Run: func(context.Context, ITime) (bool, error) {
		started <- struct{}{}
		<-release
		return false, nil
	}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	ticks <- time.UnixMilli(1000)
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop = %v, want DeadlineExceeded", err)
	}
	if err := s.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("Start during unfinished loop = %v, want ErrAlreadyStarted", err)
	}

	close(release)
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop after release: %v", err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start after the old loop finished: %v", err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("final Stop: %v", err)
	}
}

type blockingJob struct {
	started chan ITime
	release chan bool
	ended   chan error
}

func newBlockingJob() *blockingJob {
	return &blockingJob{started: make(chan ITime, 8), release: make(chan bool), ended: make(chan error, 8)}
}

func (b *blockingJob) run(ctx context.Context, now ITime) (more bool, err error) {
	defer func() { b.ended <- err }()
	b.started <- now
	select {
	case more := <-b.release:
		return more, nil
	case <-ctx.Done():
		return true, ctx.Err()
	}
}

func receive[T any](t *testing.T, what string, from <-chan T) T {
	t.Helper()
	select {
	case got := <-from:
		return got
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s in time", what)
	}
	panic("unreachable")
}

func (b *blockingJob) wantStart(t *testing.T, want ITime) {
	t.Helper()
	if got := receive(t, "start", b.started); got != want {
		t.Fatalf("started at %d, want %d", got, want)
	}
}

func (b *blockingJob) wantIdle(t *testing.T) {
	t.Helper()
	select {
	case at := <-b.started:
		t.Fatalf("an unexpected run started at %d", at)
	case <-time.After(20 * time.Millisecond):
	}
}

func (b *blockingJob) finish(t *testing.T, s *Scheduler, more bool) {
	t.Helper()
	b.release <- more
	if err := receive(t, "end", b.ended); err != nil {
		t.Fatalf("the run ended with %v", err)
	}
	waitBackground(t, s)
}

func waitBackground(t *testing.T, s *Scheduler) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, e := range s.entries() {
		for e.busy() {
			if time.Now().After(deadline) {
				t.Fatal("the background run did not end")
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestABackgroundJobHoldsUpNeitherTheClockNorOtherJobs(t *testing.T) {
	clock := &fakeClock{}
	s, _ := newTestScheduler(t, clock)
	slow := newBlockingJob()
	var after recorder
	mustRegister(t, s, Job{Name: "pr-sync", Every: 2 * time.Second, Background: true, Run: slow.run})
	mustRegister(t, s, recordingJob("after", time.Second, false, &after))

	runTicks(s, 4)
	slow.wantStart(t, 1000)
	slow.wantIdle(t)
	equalRuns(t, "after", after.got(), []ITime{1000, 2000, 3000, 4000})

	slow.finish(t, s, true)
	runTicks(s, 1)
	slow.wantStart(t, 5000)
	slow.finish(t, s, false)
	runTicks(s, 1)
	slow.wantIdle(t)
	runTicks(s, 1)
	slow.wantStart(t, 7000)
	slow.finish(t, s, false)
}

func TestMaintenanceStopsABackgroundJob(t *testing.T) {
	clock := &fakeClock{}
	s, logs := newTestScheduler(t, clock)
	slow := newBlockingJob()
	mustRegister(t, s, Job{Name: "pr-sync", Every: 2 * time.Second, Background: true, Run: slow.run})

	runTicks(s, 1)
	slow.wantStart(t, 1000)
	clock.setMaintenance(true)
	runTicks(s, 1)
	if err := receive(t, "end", slow.ended); !errors.Is(err, context.Canceled) {
		t.Fatalf("the run ended with %v, want it cancelled", err)
	}
	waitBackground(t, s)
	runTicks(s, 3)
	slow.wantIdle(t)
	clock.setMaintenance(false)
	runTicks(s, 2)
	slow.wantStart(t, 3000)
	slow.finish(t, s, false)
	if logs.Len() != 0 {
		t.Errorf("a cancelled run was logged as a failure:\n%s", logs.String())
	}
}

func TestStopCancelsABackgroundJobAndWaitsForIt(t *testing.T) {
	s, _ := newTestScheduler(t, &fakeClock{})
	ticks := make(chan time.Time)
	s.Ticks = ticks
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	mustRegister(t, s, Job{Name: "pr-sync", Every: time.Second, Background: true, Run: func(ctx context.Context, _ ITime) (bool, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
		return false, ctx.Err()
	}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ticks <- time.UnixMilli(1000)
	receive(t, "start", started)
	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(context.Background()) }()
	receive(t, "cancellation", cancelled)
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned %v before the background job ended", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := receive(t, "stop", stopped); err != nil {
		t.Fatal(err)
	}
}

func TestABackgroundJobThatFailsOrPanicsIsLoggedAndRunsAgain(t *testing.T) {
	for name, fail := range map[string]func() error{
		"disk full": func() error { return errors.New("disk full") },
		"boom":      func() error { panic("boom") },
	} {
		s, logs := newTestScheduler(t, &fakeClock{})
		var r recorder
		mustRegister(t, s, Job{Name: "failing", Every: 2 * time.Second, Background: true, Run: func(_ context.Context, now ITime) (bool, error) {
			r.add(now)
			return true, fail()
		}})
		for range 3 {
			runTicks(s, 1)
			waitBackground(t, s)
		}
		equalRuns(t, name, r.got(), []ITime{1000, 3000})
		if !strings.Contains(logs.String(), "job=failing") || !strings.Contains(logs.String(), name) {
			t.Errorf("%s: not logged:\n%s", name, logs.String())
		}
	}
}
