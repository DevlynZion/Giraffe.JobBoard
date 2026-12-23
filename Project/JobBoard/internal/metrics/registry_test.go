package metrics

import (
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
)

func TestRequestsCountByClassAndErrorKind(t *testing.T) {
	r := NewRegistry(nil)
	for _, c := range []struct {
		class  Class
		status int
	}{{ClassRead, 200}, {ClassRead, 304}, {ClassRead, 404}, {ClassWrite, 500}, {ClassWrite, 503}, {ClassWrite, 201}} {
		r.Request(c.class, c.status)
	}
	want := map[Class]RequestCount{
		ClassRead:        {ClassRead, 3, 1, 0},
		ClassWrite:       {ClassWrite, 3, 0, 2},
		ClassLongPoll:    {Class: ClassLongPoll},
		ClassEventStream: {Class: ClassEventStream},
		ClassOther:       {Class: ClassOther},
	}
	got := r.Counts().Requests
	if len(got) != len(want) {
		t.Fatalf("classes = %+v", got)
	}
	for _, c := range got {
		if c != want[c.Class] {
			t.Errorf("%s = %+v, want %+v", c.Class, c, want[c.Class])
		}
	}
}

func TestAnswerTimesAreCumulative(t *testing.T) {
	r := NewRegistry(nil)
	for _, took := range []time.Duration{-time.Second, 5 * time.Millisecond, 6 * time.Millisecond, 300 * time.Millisecond, time.Minute} {
		r.ClaimNextAnswered(took)
	}
	got := r.Counts().ClaimNext
	if got.Count != 5 || got.Sum != time.Minute+311*time.Millisecond {
		t.Errorf("count %d, sum %v", got.Count, got.Sum)
	}
	want := map[time.Duration]uint64{5 * time.Millisecond: 2, 10 * time.Millisecond: 3, 100 * time.Millisecond: 3, 300 * time.Millisecond: 4, 10 * time.Second: 4}
	for _, b := range got.Buckets {
		if n, ok := want[b.UpTo]; ok && b.Count != n {
			t.Errorf("up to %v = %d, want %d", b.UpTo, b.Count, n)
		}
	}
}

func TestStaleClaimsOfTheLastHour(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 30, 0, time.UTC)
	r := NewRegistry(func() time.Time { return now })
	r.StaleClaim()
	r.StaleClaim()
	now = now.Add(59 * time.Minute)
	r.StaleClaim()
	if c := r.Counts(); c.StaleClaimsLastHour != 3 || c.StaleClaims != 3 {
		t.Errorf("within the hour = %d of %d, want 3 of 3", c.StaleClaimsLastHour, c.StaleClaims)
	}
	now = now.Add(time.Minute)
	if c := r.Counts(); c.StaleClaimsLastHour != 1 || c.StaleClaims != 3 {
		t.Errorf("after an hour = %d of %d, want 1 of 3", c.StaleClaimsLastHour, c.StaleClaims)
	}
	r.StaleClaim()
	if c := r.Counts(); c.StaleClaimsLastHour != 2 || c.StaleClaims != 4 {
		t.Errorf("a reused minute = %d of %d, want 2 of 4", c.StaleClaimsLastHour, c.StaleClaims)
	}
}

func TestCountedFailuresStillReachTheRateLimiter(t *testing.T) {
	r, next := NewRegistry(nil), auth.NewFailureCounter()
	r.CountFailures(next).RecordFailure("10.0.0.1", time.Now())
	if c := r.Counts(); c.FailedSignIns != 1 || next.Failures("10.0.0.1").Count != 1 {
		t.Errorf("counted %d, passed on %d, want 1 and 1", c.FailedSignIns, next.Failures("10.0.0.1").Count)
	}
}

func TestANilRegistryCountsNothing(t *testing.T) {
	var r *Registry
	r.Request(ClassRead, 200)
	r.ClaimNextAnswered(time.Second)
	r.LostClaimRace()
	r.StaleClaim()
	r.Enrolled()
	r.SignInFailed()
	if c := r.Counts(); c.LostClaimRaces+c.StaleClaims+c.Enrollments+c.FailedSignIns+c.ClaimNext.Count != 0 {
		t.Errorf("counts = %+v", c)
	}
}
