package auth

import (
	"sync"
	"time"
)

type FailureRecorder interface {
	RecordFailure(source string, at time.Time)
}

type SourceLockout interface {
	CheckSource(source string) error
}

type SourceFailures struct {
	Count int
	Last  time.Time
}

type FailureCounter struct {
	mu      sync.Mutex
	sources map[string]SourceFailures
}

func NewFailureCounter() *FailureCounter {
	return &FailureCounter{sources: map[string]SourceFailures{}}
}

func (c *FailureCounter) RecordFailure(source string, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.sources[source]
	f.Count++
	f.Last = at
	c.sources[source] = f
}

func (c *FailureCounter) Failures(source string) SourceFailures {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sources[source]
}

func (c *FailureCounter) Reset(source string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sources, source)
}
