package store

import (
	"sync"
	"time"
)

type writesInFlight struct {
	mu      sync.Mutex
	next    uint64
	started map[uint64]time.Time
}

func (w *writesInFlight) begin() (end func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started == nil {
		w.started = map[uint64]time.Time{}
	}
	id := w.next
	w.next++
	w.started[id] = time.Now()
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.started, id)
	}
}

func (s *Store) LongestWrite(now time.Time) time.Duration {
	s.writes.mu.Lock()
	defer s.writes.mu.Unlock()
	var longest time.Duration
	for _, started := range s.writes.started {
		longest = max(longest, now.Sub(started))
	}
	return longest
}
