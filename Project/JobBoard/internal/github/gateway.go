package github

import (
	"context"
	"time"
)

const (
	PollShortest = time.Minute
	PollLongest  = 15 * time.Minute
)

func (b *Budget) PollInterval(ctx context.Context) (interval time.Duration, allowed bool, err error) {
	h, err := b.headroom(ctx)
	if err != nil || !h.allowed {
		return 0, false, err
	}
	return h.pollInterval(), true, nil
}

func (h headroom) pollInterval() time.Duration {
	if 2*h.spare >= h.room {
		return PollShortest
	}
	stretch := float64(h.room) / float64(2*max(h.spare, 1))
	return time.Duration(min(stretch*float64(PollShortest), float64(PollLongest)))
}
