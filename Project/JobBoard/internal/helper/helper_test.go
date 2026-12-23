package helper

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const (
	beatPath  = "POST heartbeat"
	statePath = "GET s1"
	endPath   = "POST end"

	delivered = `{"data":{"interval_ms":300000,"stale_timeout_ms":1800000},"acted_as":"robot"}`
	active    = `{"data":{"session_id":"s1","state":"active"}}`
)

var epoch = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type reply struct {
	status int
	body   string
}

var lost = reply{http.StatusBadGateway, "bad gateway"}

func ok(body string) reply {
	return reply{http.StatusOK, body}
}

func refused(code contract.Code, details string) reply {
	return reply{code.HTTPStatus(), `{"error":{"code":"` + string(code) + `","message":"no","details":{` + details + `}}}`}
}

type fixture struct {
	t      *testing.T
	dir    string
	r      *runner
	clock  time.Time
	sleeps []time.Duration

	onSleep func(count int, d time.Duration) time.Duration
	isAlive func() bool

	mu      sync.Mutex
	seen    []string
	seenAt  []time.Time
	replies map[string][]reply
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), clock: epoch, replies: map[string][]reply{
		beatPath: {ok(delivered)}, statePath: {ok(active)}, endPath: {ok(active)},
	}}
	s := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(s.Close)
	api, err := client.New(client.Options{Address: s.URL, Version: "1.0.0", SingleAttempt: true})
	if err != nil {
		t.Fatal(err)
	}
	f.r = newRunner(f.dir, testSession(), api)
	f.r.now = func() time.Time { return f.clock }
	f.r.random = func(limit time.Duration) time.Duration { return limit / 2 }
	f.r.alive = func(pid int, start time.Time) bool {
		if pid != 4242 || !start.Equal(epoch) {
			t.Errorf("watched process = %d started %s", pid, start)
		}
		return f.isAlive == nil || f.isAlive()
	}
	f.r.sleep = func(_ context.Context, d time.Duration) error {
		f.sleeps = append(f.sleeps, d)
		if len(f.sleeps) > 2000 {
			return errors.New("the helper never ended")
		}
		if f.onSleep != nil {
			d = f.onSleep(len(f.sleeps), d)
		}
		f.clock = f.clock.Add(d)
		return nil
	}
	return f
}

func testSession() Session {
	return Session{ID: "s1", PID: 4242, PIDStart: epoch, Interval: 5 * time.Minute, StaleTimeout: 30 * time.Minute, Address: "http://localhost:7744", WorktreeUID: "w1"}
}

func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	name := r.Method + " " + r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	f.mu.Lock()
	f.seen = append(f.seen, name)
	f.seenAt = append(f.seenAt, f.clock)
	script := f.replies[name]
	got := script[0]
	if len(script) > 1 {
		f.replies[name] = script[1:]
	}
	f.mu.Unlock()
	w.WriteHeader(got.status)
	_, _ = io.WriteString(w, got.body)
}

func (f *fixture) run(reason string) {
	f.t.Helper()
	got, err := f.r.run(context.Background())
	if err != nil || got != reason {
		f.t.Fatalf("run = %q, %v; want %q", got, err, reason)
	}
	entries, err := os.ReadDir(f.r.files.base + "/..")
	if err != nil || len(entries) != 0 {
		f.t.Errorf("files left behind = %v, %v", entries, err)
	}
}

func (f *fixture) requests(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.seen, want) {
		f.t.Errorf("requests = %q\nwant %q", f.seen, want)
	}
}

func (f *fixture) gaps() []time.Duration {
	var gaps []time.Duration
	last := epoch
	for i, name := range f.seen {
		if at := f.seenAt[i]; name == statePath || name == beatPath && (i == 0 || f.seen[i-1] != statePath) {
			gaps = append(gaps, at.Sub(last))
			last = at
		}
	}
	return gaps
}

func (f *fixture) marked() bool {
	f.t.Helper()
	marks, err := AtRisk(f.dir, f.clock)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(marks) > 0
}

func TestBeatsAtTheIntervalTheInstanceGives(t *testing.T) {
	f := newFixture(t)
	f.r.session.Interval = time.Minute
	f.replies[beatPath] = []reply{ok(delivered), ok(delivered), ok(delivered), refused(contract.TakenOver, "")}
	f.run("taken_over")
	f.requests(beatPath, beatPath, beatPath, beatPath)
	if got, want := f.gaps(), []time.Duration{time.Minute, 5 * time.Minute, 5 * time.Minute, 5 * time.Minute}; !slices.Equal(got, want) {
		t.Errorf("gaps = %v, want %v", got, want)
	}
}

func TestJitterStaysWithinTwentyPercent(t *testing.T) {
	r := newRunner(t.TempDir(), testSession(), nil)
	low, high := time.Duration(1<<62), time.Duration(0)
	for range 2000 {
		wait := r.nextBeat()
		low, high = min(low, wait), max(high, wait)
	}
	if low < 4*time.Minute || high > 6*time.Minute {
		t.Errorf("waits between %v and %v, want 4 to 6 minutes", low, high)
	}
	if low > 4*time.Minute+20*time.Second || high < 5*time.Minute+40*time.Second {
		t.Errorf("waits between %v and %v do not use the whole range", low, high)
	}
}

func TestRetriesWithBackoffAndConfirmsTheClaimAfterAGap(t *testing.T) {
	f := newFixture(t)
	f.replies[beatPath] = []reply{lost, ok(delivered), refused(contract.Stale, "")}
	f.replies[statePath] = []reply{lost, lost, lost, lost, lost, lost, ok(active)}
	f.run("stale")
	want := []string{beatPath}
	for range 7 {
		want = append(want, statePath)
	}
	f.requests(append(want, beatPath, beatPath)...)
	s := time.Second
	if got, want := f.gaps(), []time.Duration{300 * s, s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s, 300 * s}; !slices.Equal(got, want) {
		t.Errorf("gaps = %v, want %v", got, want)
	}
}

func TestOtherRefusalsAreRetried(t *testing.T) {
	for _, code := range []contract.Code{contract.Maintenance, contract.Internal, contract.IdentityNotResolved, contract.AccountDisabled, contract.Forbidden} {
		t.Run(string(code), func(t *testing.T) {
			f := newFixture(t)
			f.replies[beatPath] = []reply{refused(code, ""), refused(contract.TakenOver, "")}
			f.run("taken_over")
			f.requests(beatPath, statePath, beatPath)
		})
	}
}

func TestARateLimitIsWaitedOutUpToOneInterval(t *testing.T) {
	for seconds, want := range map[int]time.Duration{0: time.Second, 45: 45 * time.Second, 86400: 5 * time.Minute} {
		f := newFixture(t)
		f.replies[beatPath] = []reply{refused(contract.RateLimited, `"retry_after_seconds":`+strconv.Itoa(seconds)), refused(contract.Stale, "")}
		f.run("stale")
		if got := f.gaps(); len(got) != 2 || got[1] != want {
			t.Errorf("retry after %d s: gaps = %v, want the second to be %v", seconds, got, want)
		}
	}
}

func TestEndsWithTheClaim(t *testing.T) {
	for _, tc := range []struct {
		code            contract.Code
		details, reason string
	}{
		{contract.TakenOver, `"end_reason":"taken_over"`, "taken_over"},
		{contract.Stale, `"end_reason":"stale"`, "stale"},
		{contract.NotFound, `"end_reason":"released"`, "released"},
		{contract.NotFound, `"end_reason":"review"`, "review"},
		{contract.NotFound, `"end_reason":"done"`, "done"},
		{contract.NotFound, `"end_reason":"epoch"`, "epoch"},
		{contract.NotFound, `"end_reason":"session_ended"`, "session_ended"},
		{contract.NotFound, "", "not_found"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			f := newFixture(t)
			f.replies[beatPath] = []reply{refused(tc.code, tc.details)}
			f.run(tc.reason)
			f.requests(beatPath)

			f = newFixture(t)
			f.replies[beatPath] = []reply{lost}
			f.replies[statePath] = []reply{ok(`{"data":{"session_id":"s1","state":"ended","end_reason":"` + tc.reason + `"}}`)}
			f.run(tc.reason)
			f.requests(beatPath, statePath)
		})
	}
}

func TestEndsWithTheAgentProcess(t *testing.T) {
	f := newFixture(t)
	checks := 0
	f.isAlive = func() bool { checks++; return checks <= 3 }
	f.run(EndAgentGone)
	f.requests(beatPath, beatPath, endPath)
}

func TestTheAgentIsCheckedBeforeTheFirstWait(t *testing.T) {
	f := newFixture(t)
	f.isAlive = func() bool { return false }
	f.run(EndAgentGone)
	f.requests(endPath)
	if len(f.sleeps) != 0 {
		t.Errorf("waited %v before the first check", f.sleeps)
	}
}

func TestTheEndIsReportedAFewTimesAtMost(t *testing.T) {
	f := newFixture(t)
	f.isAlive = func() bool { return false }
	f.replies[endPath] = []reply{lost}
	f.run(EndAgentGone)
	f.requests(endPath, endPath, endPath)

	f = newFixture(t)
	f.isAlive = func() bool { return false }
	f.replies[endPath] = []reply{refused(contract.NotFound, "")}
	f.run(EndAgentGone)
	f.requests(endPath)
}

func TestMarksTheClaimAtRiskAfterHalfTheStaleTimeout(t *testing.T) {
	f := newFixture(t)
	f.replies[beatPath] = []reply{ok(delivered), lost, ok(delivered), refused(contract.Stale, "")}
	f.replies[statePath] = []reply{lost}
	lastBeat := epoch.Add(5 * time.Minute)
	var markedAt, clearedAt time.Time
	f.onSleep = func(_ int, d time.Duration) time.Duration {
		switch {
		case markedAt.IsZero() && f.marked():
			markedAt = f.clock
			marks, _ := AtRisk(f.dir, f.clock)
			want := Mark{WorktreeUID: "w1", LastHeartbeat: lastBeat, StaleAt: lastBeat.Add(30 * time.Minute)}
			if len(marks) != 1 || marks[0] != want {
				t.Errorf("marks = %+v, want %+v", marks, want)
			}
			f.mu.Lock()
			f.replies[statePath] = []reply{ok(active)}
			f.mu.Unlock()
		case !markedAt.IsZero() && clearedAt.IsZero() && !f.marked():
			clearedAt = f.clock
		}
		return d
	}
	f.run("stale")
	if risk := markedAt.Sub(lastBeat); risk < 15*time.Minute || risk > 15*time.Minute+maxBackoff {
		t.Errorf("marked %v after the last heartbeat, want 15 min", risk)
	}
	if clearedAt.IsZero() || clearedAt.Sub(markedAt) > maxBackoff {
		t.Errorf("marked at %v, cleared at %v", markedAt, clearedAt)
	}
}

func TestAMachineThatSleptBeatsAtOnce(t *testing.T) {
	f := newFixture(t)
	f.replies[beatPath] = []reply{ok(delivered), refused(contract.Stale, "")}
	atRisk := false
	f.onSleep = func(count int, d time.Duration) time.Duration {
		if count == 2 {
			return d + 20*time.Minute
		}
		return d
	}
	alive := f.isAlive
	f.isAlive = func() bool {
		atRisk = atRisk || f.marked()
		return alive == nil || alive()
	}
	f.run("stale")
	f.requests(statePath, beatPath, beatPath)
	if got := f.gaps(); got[0] != 2*clockCheck+20*time.Minute {
		t.Errorf("gaps = %v, want a beat right after waking up", got)
	}
	if !atRisk {
		t.Error("the claim was not at risk after 20 of 30 minutes asleep")
	}
}

func TestAClockSetBackDoesNotHideTheRisk(t *testing.T) {
	f := newFixture(t)
	f.replies[beatPath] = []reply{lost}
	f.replies[statePath] = []reply{lost}
	var marked bool
	f.onSleep = func(count int, d time.Duration) time.Duration {
		marked = marked || f.marked()
		if count == 1 {
			return d - 5*time.Hour
		}
		return d
	}
	f.isAlive = func() bool { return len(f.sleeps) == 0 || f.clock.Before(epoch.Add(-5*time.Hour+16*time.Minute)) }
	f.run(EndAgentGone)
	if !marked {
		t.Error("the claim was never marked at risk")
	}
}

func TestASecondHelperForTheSessionDoesNothing(t *testing.T) {
	f := newFixture(t)
	release, err := f.r.files.reserve()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := os.ReadFile(f.r.files.base + pidSuffix)
	if err != nil || strings.TrimSpace(string(pid)) != strconv.Itoa(os.Getpid()) {
		t.Errorf("pid file = %q, %v", pid, err)
	}
	if got, err := f.r.run(context.Background()); err != nil || got != EndAlreadyRunning {
		t.Errorf("second helper = %q, %v", got, err)
	}
	f.requests()
	if _, err := os.Stat(f.r.files.base + pidSuffix); err != nil {
		t.Errorf("the second helper touched the pid file: %v", err)
	}
	release()
	f.replies[beatPath] = []reply{refused(contract.Stale, "")}
	f.run("stale")
}

func TestAStoppedHelperRemovesItsPidFile(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.r.sleep = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	if _, err := f.r.run(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("run = %v, want canceled", err)
	}
	if _, err := os.Stat(f.r.files.base + pidSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pid file: %v", err)
	}
}

func TestAMarkOutlivesItsHelperOnlyUntilTheClaimIsStale(t *testing.T) {
	dir := t.TempDir()
	files := filesOf(dir, "s1")
	release, err := files.reserve()
	if err != nil {
		t.Fatal(err)
	}
	if err := files.mark(Mark{WorktreeUID: "w1", LastHeartbeat: epoch, StaleAt: epoch.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	count := func(at time.Time) int {
		t.Helper()
		marks, err := AtRisk(dir, at)
		if err != nil {
			t.Fatal(err)
		}
		return len(marks)
	}
	if count(epoch) != 1 || count(epoch.Add(2*time.Hour)) != 1 {
		t.Error("the mark of a running helper does not count")
	}
	release()
	if count(epoch.Add(59*time.Minute)) != 1 {
		t.Error("the mark of a crashed helper does not count before the claim is stale")
	}
	if count(epoch.Add(time.Hour)) != 0 || count(epoch) != 0 {
		t.Error("the mark of a crashed helper stays after the claim is stale")
	}
}

func TestAtRiskIgnoresOtherFiles(t *testing.T) {
	dir := t.TempDir()
	if marks, err := AtRisk(dir, epoch); err != nil || marks != nil {
		t.Errorf("without a folder = %v, %v", marks, err)
	}
	files := filesOf(dir, "s1")
	release, err := files.reserve()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.WriteFile(files.base+atRiskSuffix, []byte(`{"worktree`), 0o600); err != nil {
		t.Fatal(err)
	}
	if marks, err := AtRisk(dir, epoch); err != nil || len(marks) != 0 {
		t.Errorf("half a mark = %v, %v", marks, err)
	}
}

func TestBackoff(t *testing.T) {
	want := []int{1, 2, 4, 8, 16, 30, 30}
	for i, seconds := range want {
		if got := backoff(i); got != time.Duration(seconds)*time.Second {
			t.Errorf("backoff(%d) = %v, want %d s", i, got, seconds)
		}
	}
	if got := backoff(1 << 20); got != maxBackoff {
		t.Errorf("backoff after many failures = %v", got)
	}
	if milliseconds(1<<62) <= 0 {
		t.Error("a huge number of milliseconds overflows")
	}
}
