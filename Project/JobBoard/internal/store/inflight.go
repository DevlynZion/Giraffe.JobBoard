package store

import (
	"context"
	"sync"
	"time"

	sqlite3 "modernc.org/sqlite/lib"
)

const RecheckPause = 5 * time.Second

type writeOutcome int

const (
	writeRefused writeOutcome = iota
	writeCommitted
	writeBlocked
)

type writeProgress struct {
	mu              sync.Mutex
	next            uint64
	started         map[uint64]time.Time
	committedAt     time.Time
	blockedSince    time.Time
	storageFailedAt time.Time
	closed          bool
	rechecking      bool
	wake            chan struct{}
	stop            context.CancelFunc
	rechecks        sync.WaitGroup
}

func (p *writeProgress) begin() (end func(writeOutcome)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.beginLocked()
}

func (p *writeProgress) beginLocked() (end func(writeOutcome)) {
	if p.started == nil {
		p.started = map[uint64]time.Time{}
	}
	id, started := p.next, time.Now()
	p.next++
	p.started[id] = started
	return func(outcome writeOutcome) {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.started, id)
		switch outcome {
		case writeCommitted:
			p.committedAt = time.Now()
			p.blockedSince = time.Time{}
			p.wakeLocked()
		case writeBlocked:
			if p.blockedSince.IsZero() {
				p.blockedSince = started
				if p.committedAt.After(started) {
					p.blockedSince = p.committedAt
				}
				p.wakeLocked()
			}
		}
	}
}

func (p *writeProgress) wakeLocked() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *writeProgress) storageFailed() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.storageFailedAt = time.Now()
}

func (p *writeProgress) lastStorageFailure() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.storageFailedAt
}

func (p *writeProgress) longest(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	var longest time.Duration
	if !p.blockedSince.IsZero() {
		longest = now.Sub(p.blockedSince)
	}
	for _, started := range p.started {
		longest = max(longest, now.Sub(started))
	}
	return longest
}

func (p *writeProgress) close() {
	p.mu.Lock()
	p.closed = true
	if p.stop != nil {
		p.stop()
	}
	p.mu.Unlock()
	p.rechecks.Wait()
}

func (d *Database) write(ctx context.Context, fn func(q *Queries) error) error {
	return d.track(ctx, d.writes.begin(), fn)
}

func (d *Database) track(ctx context.Context, end func(writeOutcome), fn func(q *Queries) error) error {
	outcome := writeRefused
	defer func() {
		end(outcome)
		if outcome == writeBlocked {
			d.startRechecks()
		}
	}()
	var refused error
	err := runTx(ctx, d.Writer, nil, func(q *Queries) error {
		refused = fn(q)
		return refused
	})
	switch {
	case err == nil:
		outcome = writeCommitted
	case refused == nil && ctx.Err() == nil:
		outcome = writeBlocked
	}
	if code := sqliteCode(err); code == sqlite3.SQLITE_FULL || code == sqlite3.SQLITE_IOERR {
		d.writes.storageFailed()
	}
	return err
}

func (d *Database) startRechecks() {
	p := &d.writes
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.rechecking || p.blockedSince.IsZero() {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	wake := make(chan struct{}, 1)
	p.rechecking, p.wake, p.stop = true, wake, stop
	p.rechecks.Go(func() {
		defer stop()
		d.recheckWhileBlocked(ctx, wake)
	})
}

func (d *Database) recheckWhileBlocked(ctx context.Context, wake <-chan struct{}) {
	for {
		end, blocked := d.writes.beginRecheck()
		if !blocked {
			return
		}
		if end != nil {
			_ = d.track(ctx, end, func(*Queries) error { return nil })
		}
		select {
		case <-wake:
		case <-ctx.Done():
		case <-time.After(RecheckPause):
		}
	}
}

func (p *writeProgress) beginRecheck() (end func(writeOutcome), blocked bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.blockedSince.IsZero() {
		p.rechecking = false
		return nil, false
	}
	if len(p.started) > 0 {
		return nil, true
	}
	return p.beginLocked(), true
}

func (s *Store) LongestWrite(now time.Time) time.Duration {
	return max(s.Task.writes.longest(now), s.Security.writes.longest(now))
}

func (s *Store) LastStorageFailure() time.Time {
	task, security := s.Task.writes.lastStorageFailure(), s.Security.writes.lastStorageFailure()
	if security.After(task) {
		return security
	}
	return task
}
