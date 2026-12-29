package github

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestPollingSlowsDownTowardsTheReserve(t *testing.T) {
	f := newFixture(t)
	want := func(when string, interval time.Duration, allowed bool) {
		t.Helper()
		got, ok, err := f.client.Budget.PollInterval(context.Background())
		if err != nil || ok != allowed || got != interval {
			t.Errorf("%s: PollInterval = %v, %v, %v, want %v, %v", when, got, ok, err, interval, allowed)
		}
	}
	want("before the first call", time.Minute, true)
	reset := f.now.Add(time.Hour)
	for _, step := range []struct {
		remaining int64
		interval  time.Duration
		allowed   bool
	}{
		{5000, time.Minute, true},
		{3000, time.Minute, true},
		{2000, 2 * time.Minute, true},
		{1500, 4 * time.Minute, true},
		{1100, 15 * time.Minute, true},
		{1000, 15 * time.Minute, true},
		{999, 0, false},
		{500, 0, false},
	} {
		f.spend(5000, step.remaining, reset, "graphql")
		want(fmt.Sprint(step.remaining, " left"), step.interval, step.allowed)
	}
	f.reserve("0")
	want("with a smaller reserve", 5*time.Minute, true)
	f.advance(time.Hour)
	want("after the reset", time.Minute, true)
	if err := f.client.Budget.recordRetry(context.Background(), f.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	want("before the time a rate limit named", 0, false)
}
