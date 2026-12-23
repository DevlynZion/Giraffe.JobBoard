package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

const (
	RequestTimeout = 15 * time.Second

	jitterShare    = 5
	minInterval    = time.Second
	backoffBase    = time.Second
	maxBackoff     = 30 * time.Second
	clockCheck     = 15 * time.Second
	clockTolerance = 10 * time.Second
	endAttempts    = 3
)

const (
	EndAgentGone      = client.SessionEnded
	EndAlreadyRunning = "already_running"
)

type Instance interface {
	AgentSession(ctx context.Context, id string) (client.AgentSession, error)
	SendHeartbeat(ctx context.Context, id string, opts ...client.WriteOption) (client.Acted[client.Heartbeat], error)
	EndAgentSession(ctx context.Context, id string, opts ...client.WriteOption) (client.Acted[client.AgentSession], error)
}

type runner struct {
	session  Session
	instance Instance
	files    sessionFiles
	alive    func(pid int, start time.Time) bool
	now      func() time.Time
	sleep    func(ctx context.Context, d time.Duration) error
	random   func(limit time.Duration) time.Duration

	delivered time.Time
	marked    bool
	markedFor time.Time
}

func Run(ctx context.Context, configDir string, s Session, instance Instance) (string, error) {
	return newRunner(configDir, s, instance).run(ctx)
}

func newRunner(configDir string, s Session, instance Instance) *runner {
	return &runner{
		session:  s,
		instance: instance,
		files:    filesOf(configDir, s.ID),
		alive:    proc.Alive,
		now:      func() time.Time { return time.Now().Round(0) },
		sleep:    sleep,
		random:   random,
	}
}

func (r *runner) run(ctx context.Context) (string, error) {
	if err := r.session.validate(); err != nil {
		return "", err
	}
	release, err := r.files.reserve()
	if errors.Is(err, filelock.ErrLocked) {
		return EndAlreadyRunning, nil
	}
	if err != nil {
		return "", err
	}
	defer release()
	reason, err := r.keepAlive(ctx)
	if err == nil {
		_ = r.files.unmark()
	}
	return reason, err
}

func (r *runner) keepAlive(ctx context.Context) (string, error) {
	r.delivered = r.now()
	r.marked = true
	if !r.agentRuns() {
		r.end(ctx)
		return EndAgentGone, nil
	}
	wait, failures, gap := r.nextBeat(), 0, false
	for {
		jumped, err := r.pause(ctx, wait)
		if err != nil {
			return "", err
		}
		gap = gap || jumped
		if !r.agentRuns() {
			r.end(ctx)
			return EndAgentGone, nil
		}
		reason, err := r.beat(ctx, gap)
		switch {
		case reason != "":
			return reason, nil
		case ctx.Err() != nil:
			return "", ctx.Err()
		case err != nil:
			r.markWhenAtRisk()
			wait = max(backoff(failures), min(retryAfter(err), r.session.Interval))
			failures++
			gap = true
		default:
			wait, failures, gap = r.nextBeat(), 0, false
		}
	}
}

func (r *runner) agentRuns() bool {
	return r.alive(r.session.PID, r.session.PIDStart)
}

func (r *runner) nextBeat() time.Duration {
	spread := r.session.Interval / jitterShare
	return r.session.Interval - spread + r.random(2*spread)
}

func (r *runner) pause(ctx context.Context, d time.Duration) (jumped bool, err error) {
	for d > 0 {
		step := min(d, clockCheck)
		before := r.now()
		if err := r.sleep(ctx, step); err != nil {
			return false, err
		}
		drift := r.now().Sub(before) - step
		if drift < -clockTolerance {
			r.delivered = r.delivered.Add(drift)
			return true, nil
		}
		r.markWhenAtRisk()
		if drift > clockTolerance {
			return true, nil
		}
		d -= step
	}
	return false, nil
}

func (r *runner) beat(ctx context.Context, confirm bool) (reason string, err error) {
	if confirm {
		state, err := r.instance.AgentSession(ctx, r.session.ID)
		if err != nil {
			return endReason(err), err
		}
		if state.State != client.SessionActive {
			return orElse(state.EndReason, client.SessionEnded), nil
		}
	}
	sent := r.now()
	got, err := r.instance.SendHeartbeat(ctx, r.session.ID)
	if err != nil {
		return endReason(err), err
	}
	r.delivered = sent
	if r.marked && r.files.unmark() == nil {
		r.marked = false
	}
	if interval := milliseconds(got.Data.IntervalMS); interval > 0 {
		r.session.Interval = max(interval, minInterval)
	}
	if stale := milliseconds(got.Data.StaleTimeoutMS); stale > 0 {
		r.session.StaleTimeout = stale
	}
	return "", nil
}

func (r *runner) markWhenAtRisk() {
	if r.now().Sub(r.delivered) < r.session.StaleTimeout/2 || r.markedFor.Equal(r.delivered) {
		return
	}
	err := r.files.mark(Mark{
		WorktreeUID:   r.session.WorktreeUID,
		LastHeartbeat: r.delivered.UTC(),
		StaleAt:       r.delivered.Add(r.session.StaleTimeout).UTC(),
	})
	if err == nil {
		r.marked, r.markedFor = true, r.delivered
	}
}

func (r *runner) end(ctx context.Context) {
	for attempt := range endAttempts {
		_, err := r.instance.EndAgentSession(ctx, r.session.ID)
		if err == nil || endReason(err) != "" || attempt == endAttempts-1 {
			return
		}
		if r.sleep(ctx, backoff(attempt)) != nil {
			return
		}
	}
}

func endReason(err error) string {
	switch code := contract.CodeOf(err); code {
	case contract.TakenOver, contract.Stale, contract.NotFound:
		var refused *client.Error
		if errors.As(err, &refused) {
			return orElse(refused.Details.EndReason, string(code))
		}
		return string(code)
	}
	return ""
}

func retryAfter(err error) time.Duration {
	var refused *client.Error
	if !errors.As(err, &refused) || refused.Code != contract.RateLimited {
		return 0
	}
	return max(milliseconds(refused.Details.RetryAfterMS), time.Duration(min(refused.Details.RetryAfterSeconds, maxMilliseconds/1000))*time.Second)
}

const maxMilliseconds = int64(1<<63-1) / int64(time.Millisecond)

func milliseconds(ms int64) time.Duration {
	return time.Duration(min(ms, maxMilliseconds)) * time.Millisecond
}

func backoff(failures int) time.Duration {
	return min(backoffBase<<min(failures, 10), maxBackoff)
}

func orElse(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func random(limit time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(limit)+1))
	if err != nil {
		return limit / 2
	}
	return time.Duration(n.Int64())
}
