package store

import (
	"context"
	"sync"
	"time"
)

type writeOutcome int

const (
	writeRefused writeOutcome = iota
	writeCommitted
	writeBlocked
)

type writeProgress struct {
	mu           sync.Mutex
	next         uint64
	started      map[uint64]time.Time
	committedAt  time.Time
	blockedSince time.Time
	closed       bool
	rechecks     sync.WaitGroup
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
		case writeBlocked:
			if p.blockedSince.IsZero() {
				p.blockedSince = started
				if p.committedAt.After(started) {
					p.blockedSince = p.committedAt
				}
			}
		}
	}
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
	p.mu.Unlock()
	p.rechecks.Wait()
}

func (d *Database) write(ctx context.Context, fn func(q *Queries) error) error {
	return d.track(ctx, d.writes.begin(), fn)
}

func (d *Database) track(ctx context.Context, end func(writeOutcome), fn func(q *Queries) error) error {
	outcome := writeRefused
	defer func() { end(outcome) }()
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
	return err
}

func (d *Database) recheck() {
	p := &d.writes
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.blockedSince.IsZero() || len(p.started) > 0 {
		return
	}
	end := p.beginLocked()
	p.rechecks.Go(func() {
		_ = d.track(context.Background(), end, func(*Queries) error { return nil })
	})
}

func (s *Store) LongestWrite(now time.Time) time.Duration {
	return max(s.Task.writes.longest(now), s.Security.writes.longest(now))
}

func (s *Store) RecheckBlockedWriters() {
	s.Task.recheck()
	s.Security.recheck()
}
