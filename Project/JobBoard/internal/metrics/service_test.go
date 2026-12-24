package metrics

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

var at = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

type parked int

func (p parked) ParkedClaimNext() int { return int(p) }

type fixture struct {
	t        *testing.T
	dir      string
	st       *store.Store
	registry *Registry
	svc      *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, dir: dir, st: st, registry: NewRegistry(func() time.Time { return at })}
	f.svc = NewService(st, f.registry)
	f.svc.Now = func() time.Time { return at }
	f.svc.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.exec("INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, ?)", ago(time.Hour))
	f.exec("INSERT INTO account (id, name, name_skeleton, kind, state, created_at) VALUES (1, 'alice', 'alice', 'human', 'active', 1), (2, 'robot', 'robot', 'agent', 'active', 1), (3, 'gone', 'gone', 'agent', 'disabled', 1)")
	return f
}

func ago(d time.Duration) int64 {
	return at.Add(-d).UnixMilli()
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) backup(age time.Duration, finished, failure any) {
	f.t.Helper()
	f.exec("INSERT INTO backup (kind, path, started_at, finished_at, schema_version, epoch, error) VALUES ('scheduled', 'p', ?, ?, 1, 1, ?)", ago(age), finished, failure)
}

func (f *fixture) wantHealth(name string, reasons ...string) {
	f.t.Helper()
	status := StatusOK
	if len(reasons) > 0 {
		status = StatusDegraded
	}
	if h := f.svc.Health(context.Background()); h.Status != status || !slices.Equal(h.Reasons, reasons) {
		f.t.Errorf("%s: health = %+v, want %s %v", name, h, status, reasons)
	}
}

func (f *fixture) report() Report {
	f.t.Helper()
	r, err := f.svc.Report(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) schedule(name string) {
	f.t.Helper()
	f.exec("INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_schedule', ?, 1) ON CONFLICT (key) DO UPDATE SET value = excluded.value", strconv.Quote(name))
}

func TestHealthFollowsTheLastSuccessfulBackup(t *testing.T) {
	const limit = 48 * time.Hour
	f := newFixture(t)
	f.wantHealth("a new instance without a backup")
	f.exec("UPDATE instance SET created_at = ?", ago(limit+time.Millisecond))
	f.wantHealth("an old instance without a backup", ReasonBackupOverdue)
	f.backup(limit+time.Millisecond, 1, nil)
	f.backup(time.Hour, 1, "disk full")
	f.backup(time.Minute, nil, nil)
	f.backup(-time.Hour, 1, nil)
	f.wantHealth("only failed, unfinished and future backups since", ReasonBackupOverdue)
	if got := f.report(); !got.LastBackup.Equal(at.Add(-limit-time.Millisecond)) || got.Status != StatusDegraded {
		t.Errorf("last backup = %v, status %s", got.LastBackup, got.Status)
	}
	f.backup(limit, 1, nil)
	f.wantHealth("a backup of exactly 48 hours old")
}

func TestBackupOverdueFollowsTheSchedule(t *testing.T) {
	const never = 0
	limits := map[string]time.Duration{"off": never, "hourly": 48 * time.Hour, "daily": 48 * time.Hour, "weekly": 8 * 24 * time.Hour}
	def, _ := settings.Lookup(settings.BackupSchedule)
	if len(def.Values) != len(limits) {
		t.Errorf("schedules = %v, want a limit for each", def.Values)
	}
	for _, name := range def.Values {
		limit, known := limits[name]
		if !known {
			t.Errorf("no limit for the schedule %s", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.schedule(name)
			check := func(what string, age time.Duration, reasons ...string) {
				t.Helper()
				f.wantHealth(what, reasons...)
				if got := f.report(); !slices.Equal(got.Reasons, reasons) {
					t.Errorf("%s: report = %v, want %v", what, got.Reasons, reasons)
				} else if age != 0 && !got.LastBackup.Equal(at.Add(-age)) {
					t.Errorf("%s: last backup = %v, want %v ago", what, got.LastBackup, age)
				}
			}
			if limit == never {
				f.exec("UPDATE instance SET created_at = ?", ago(1000*24*time.Hour))
				check("an old instance without a backup", 0)
				f.backup(900*24*time.Hour, 1, nil)
				check("an old backup", 900*24*time.Hour)
				return
			}
			under, over := limit-time.Millisecond, limit+time.Millisecond
			f.exec("UPDATE instance SET created_at = ?", ago(under))
			check("an instance just under the limit without a backup", 0)
			f.exec("UPDATE instance SET created_at = ?", ago(over))
			check("an instance just over the limit without a backup", 0, ReasonBackupOverdue)
			f.backup(over, 1, nil)
			check("a backup just over the limit", over, ReasonBackupOverdue)
			f.backup(under, 1, nil)
			f.exec("UPDATE backup SET kind = 'manual' WHERE started_at = ?", ago(under))
			check("a manual backup just under the limit", under)
		})
	}
}

func TestAChangedBackupScheduleAppliesToTheNextCheck(t *testing.T) {
	f := newFixture(t)
	f.backup(3*24*time.Hour, 1, nil)
	f.wantHealth("the default schedule", ReasonBackupOverdue)
	f.schedule("weekly")
	f.wantHealth("weekly")
	f.schedule("hourly")
	f.wantHealth("hourly", ReasonBackupOverdue)
	f.schedule("off")
	f.wantHealth("off")
	f.schedule("daily")
	f.wantHealth("daily", ReasonBackupOverdue)
}

func TestHealthReportsAStuckWriter(t *testing.T) {
	f := newFixture(t)
	f.svc.Now = time.Now
	f.exec("UPDATE instance SET created_at = ?", time.Now().UnixMilli())
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- f.st.WriteTx(context.Background(), func(*store.Queries) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	f.wantHealth("a write that just started")
	f.svc.Now = func() time.Time { return time.Now().Add(MaxWriterStall + time.Millisecond) }
	f.wantHealth("a write of more than 5 seconds", ReasonWriterStuck)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.wantHealth("after the write")
}

func (f *fixture) lockFromOutside(write func(*store.Store) func(context.Context, func(*store.Queries) error) error) (release func()) {
	f.t.Helper()
	outside, err := store.Open(context.Background(), f.dir, store.Options{ExistingOnly: true})
	if err != nil {
		f.t.Fatal(err)
	}
	entered, free, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- write(outside)(context.Background(), func(*store.Queries) error {
			close(entered)
			<-free
			return nil
		})
	}()
	release = sync.OnceFunc(func() {
		close(free)
		if err := errors.Join(<-done, outside.Close()); err != nil {
			f.t.Error(err)
		}
	})
	f.t.Cleanup(release)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		f.t.Fatal("the second connection did not get the write lock")
	}
	return release
}

func (f *fixture) becomesHealthy() {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); f.svc.Health(context.Background()).Status != StatusOK; {
		if time.Now().After(deadline) {
			f.t.Fatal("still degraded after the lock was released")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func nothing(*store.Queries) error { return nil }

func TestHealthReportsAWriterLockedOutByAnotherConnection(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(*store.Store) func(context.Context, func(*store.Queries) error) error
	}{
		{"task", func(s *store.Store) func(context.Context, func(*store.Queries) error) error { return s.WriteTx }},
		{"security", func(s *store.Store) func(context.Context, func(*store.Queries) error) error { return s.SecurityWriteTx }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.svc.Now = time.Now
			f.exec("UPDATE instance SET created_at = ?", time.Now().UnixMilli())
			release := f.lockFromOutside(c.write)
			started := time.Now()
			for attempt := range 2 {
				if err := c.write(f.st)(context.Background(), nothing); err == nil {
					t.Fatalf("attempt %d wrote through the lock", attempt+1)
				}
			}
			if held := f.st.LongestWrite(time.Now()); held < time.Since(started)-time.Second {
				t.Errorf("held up for %v after %v, the failed attempts are forgotten", held, time.Since(started))
			}
			f.wantHealth("locked out", ReasonWriterStuck)
			release()
			f.becomesHealthy()
			if held := f.st.LongestWrite(time.Now()); held > MaxWriterStall {
				t.Errorf("held up for %v after the release", held)
			}
		})
	}
}

func (f *fixture) failFastOnALock(database *store.Database) {
	f.t.Helper()
	if _, err := database.Writer.Exec("PRAGMA busy_timeout = 50"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) recoversWithoutAHealthCheck() {
	f.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); f.st.LongestWrite(time.Now()) != 0; {
		if time.Now().After(deadline) {
			f.t.Fatal("the store still counts the security store as blocked after the lock is gone")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestALockThatIsGoneCausesNoLaterAlarm(t *testing.T) {
	for _, c := range []struct {
		name string
		held time.Duration
	}{
		{"released during the first recheck", 0},
		{"released after the first recheck is blocked too", 500 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.failFastOnALock(f.st.Security)
			release := f.lockFromOutside(func(s *store.Store) func(context.Context, func(*store.Queries) error) error { return s.SecurityWriteTx })
			if err := f.st.SecurityWriteTx(context.Background(), nothing); err == nil {
				t.Fatal("wrote through the lock")
			}
			time.Sleep(c.held)
			f.svc.Now = func() time.Time { return time.Now().Add(time.Minute) }
			f.exec("UPDATE instance SET created_at = ?", time.Now().UnixMilli())
			if f.st.LongestWrite(time.Now()) == 0 {
				t.Fatal("the blocked write is forgotten while the lock is held")
			}
			release()
			f.recoversWithoutAHealthCheck()
			f.wantHealth("the next health check")
		})
	}
}

func (f *fixture) fillTheTaskStore() error {
	f.t.Helper()
	f.exec("PRAGMA max_page_count = 1")
	return f.st.WriteTx(context.Background(), func(q *store.Queries) error {
		if err := q.InsertSchemaMigration(context.Background(), db.InsertSchemaMigrationParams{Version: 9999, AppliedAt: 1, AppVersion: strings.Repeat("x", 1<<20)}); err != nil {
			return fmt.Errorf("fill the store: %w", err)
		}
		return nil
	})
}

func TestHealthReportsFailingStorageForFiveMinutes(t *testing.T) {
	f := newFixture(t)
	f.svc.Now = time.Now
	f.exec("UPDATE instance SET created_at = ?", time.Now().UnixMilli())
	f.wantHealth("before the failure")
	if err := f.fillTheTaskStore(); err == nil {
		t.Fatal("wrote past the page limit")
	}
	f.wantHealth("a write on a full disk", ReasonStorageFailing)
	if err := f.st.WriteTx(context.Background(), nothing); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE instance SET name = 'small'")
	f.wantHealth("after a small write succeeds", ReasonStorageFailing)
	failed := f.st.LastStorageFailure()
	f.svc.Now = func() time.Time { return failed.Add(StorageFailureWindow) }
	f.wantHealth("exactly 5 minutes later", ReasonStorageFailing)
	f.svc.Now = func() time.Time { return failed.Add(StorageFailureWindow + time.Nanosecond) }
	f.wantHealth("more than 5 minutes later")
}

func TestRefusedAndAbandonedWritesDoNotLookStuck(t *testing.T) {
	f := newFixture(t)
	refused := errors.New("refused")
	if err := f.st.WriteTx(context.Background(), func(*store.Queries) error { return refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.st.WriteTx(gone, nothing); err == nil {
		t.Fatal("a cancelled write committed")
	}
	if held := f.st.LongestWrite(time.Now().Add(time.Hour)); held != 0 {
		t.Errorf("held up for %v, want 0", held)
	}
}

func TestHealthLogsAnUnreadableStoreButNotACallerThatLeft(t *testing.T) {
	f := newFixture(t)
	var logs strings.Builder
	f.svc.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	f.svc.Health(gone)
	if logs.Len() != 0 {
		t.Errorf("a caller that left is logged: %s", logs.String())
	}
	if err := f.st.Task.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	f.svc.Health(context.Background())
	if !strings.Contains(logs.String(), "cannot read the task store") {
		t.Errorf("logs = %q", logs.String())
	}
}

func TestHealthWithoutAReadableStore(t *testing.T) {
	f := newFixture(t)
	if err := f.st.Task.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	f.wantHealth("closed", ReasonStoreUnreadable)
}

func TestReportReadsTheStores(t *testing.T) {
	f := newFixture(t)
	if r := f.report(); r.GitHub != nil || !r.LastBackup.IsZero() || r.Review != (Review{}) || len(r.ClientVersions) != 0 || r.ReviewOldestAge() != 0 {
		t.Errorf("empty = %+v", r)
	}
	f.exec("INSERT INTO board (id, key, name, archived_at, deleted_at, created_at, updated_at) VALUES (1, 'GJ', 'a', NULL, NULL, 1, 1), (2, 'WEB', 'b', NULL, NULL, 1, 1), (3, 'OLD', 'c', 1, NULL, 1, 1), (4, 'DEL', 'd', 1, 1, 1, 1)")
	for i, c := range []struct {
		board  int
		stage  string
		closed int
		age    time.Duration
	}{{1, "review", 0, time.Hour}, {2, "review", 0, 3 * time.Hour}, {1, "review", 1, 9 * time.Hour}, {1, "ready", 0, 9 * time.Hour}, {3, "review", 0, 9 * time.Hour}, {4, "review", 0, 9 * time.Hour}} {
		f.exec("INSERT INTO ticket (board_id, number, title, stage, closed, rank, review_entered_at, created_at, updated_at) VALUES (?, ?, 't', ?, ?, 'a', ?, 1, 1)", c.board, i+1, c.stage, c.closed, ago(c.age))
	}
	for i, c := range []struct {
		account          int
		version          any
		revoked, expires any
	}{
		{1, "1.2.0", nil, nil}, {2, "1.2.0", nil, ago(-time.Hour)}, {1, "1.1.0", nil, nil}, {1, nil, nil, nil},
		{1, "0.1.0", 1, nil}, {1, "0.2.0", nil, ago(0)}, {3, "0.3.0", nil, nil},
	} {
		f.exec("INSERT INTO api_token (account_id, token_hash, hint, created_at, revoked_at, expires_at, last_client_version) VALUES (?, ?, 'h', 1, ?, ?, ?)", c.account, []byte{byte(i)}, c.revoked, c.expires, c.version)
	}
	f.exec("INSERT INTO github_state (id) VALUES (1)")
	if r := f.report(); r.GitHub != nil {
		t.Errorf("GitHub without a known budget = %+v", r.GitHub)
	}
	f.exec("UPDATE github_state SET rate_limit = 5000, rate_remaining = 0, rate_reset_at = ?", ago(-time.Minute))
	f.svc.Waiting = parked(4)

	r := f.report()
	if r.Review.Waiting != 2 || r.ReviewOldestAge() != 3*time.Hour {
		t.Errorf("review = %+v, age %v, want 2 and 3h", r.Review, r.ReviewOldestAge())
	}
	if want := []ClientVersion{{"1.2.0", 2}, {"1.1.0", 1}}; !slices.Equal(r.ClientVersions, want) {
		t.Errorf("client versions = %v, want %v", r.ClientVersions, want)
	}
	if r.GitHub == nil || *r.GitHub != (GitHubBudget{Limit: 5000, Remaining: 0, ResetAt: at.Add(time.Minute)}) {
		t.Errorf("GitHub = %+v", r.GitHub)
	}
	if r.ClaimNextWaiting != 4 {
		t.Errorf("waiting = %d, want 4", r.ClaimNextWaiting)
	}
}

func TestStatusIsForHumans(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		p    auth.Principal
		want contract.Code
	}{
		{auth.Principal{AccountID: 1, Kind: auth.KindHuman, Scope: auth.ScopeNoAdmin}, contract.OK},
		{auth.Principal{AccountID: 2, Kind: auth.KindAgent}, contract.Forbidden},
		{auth.Principal{}, contract.IdentityNotResolved},
	} {
		if _, err := f.svc.Status(context.Background(), c.p); contract.CodeOf(err) != c.want {
			t.Errorf("%q: %v, want %s", c.p.Kind, err, c.want)
		}
	}
}

var (
	samplePattern = regexp.MustCompile(`^([a-z_]+)(?:\{((?:[a-z_]+="(?:[^"\\\n]|\\[\\"n])*",?)+)\})? (\S+)$`)
	suffixes      = []string{"_bucket", "_sum", "_count"}
)

func parseExposition(t *testing.T, text string) map[string]float64 {
	t.Helper()
	if !strings.HasSuffix(text, "\n") {
		t.Error("the last line has no line feed")
	}
	types, samples := map[string]string{}, map[string]float64{}
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if rest, ok := strings.CutPrefix(line, "# TYPE "); ok {
			name, kind, _ := strings.Cut(rest, " ")
			if types[name] != "" || !slices.Contains([]string{"counter", "gauge", "histogram"}, kind) {
				t.Errorf("bad or repeated type line %q", line)
			}
			types[name] = kind
			continue
		}
		if strings.HasPrefix(line, "# HELP ") {
			continue
		}
		m := samplePattern.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("line %q is not a sample", line)
			continue
		}
		family := m[1]
		for _, suffix := range suffixes {
			if base := strings.TrimSuffix(family, suffix); types[base] == "histogram" {
				family = base
			}
		}
		if types[family] == "" {
			t.Errorf("sample %q comes before its type", line)
		}
		value, err := strconv.ParseFloat(m[3], 64)
		if err != nil || math.IsNaN(value) {
			t.Errorf("sample %q has no number", line)
		}
		key := m[1]
		if m[2] != "" {
			key += "{" + m[2] + "}"
		}
		if _, twice := samples[key]; twice {
			t.Errorf("sample %s appears twice", key)
		}
		samples[key] = value
	}
	return samples
}

func TestExpositionParses(t *testing.T) {
	f := newFixture(t)
	f.registry.Request(ClassWrite, 409)
	f.registry.ClaimNextAnswered(20 * time.Millisecond)
	f.registry.ClaimNextAnswered(20 * time.Second)
	f.registry.LostClaimRace()
	f.registry.StaleClaim()
	f.registry.Enrolled()
	f.registry.SignInFailed()
	f.backup(90*time.Second, 1, nil)
	f.exec("INSERT INTO github_state (id, rate_remaining) VALUES (1, 4321)")
	f.exec("INSERT INTO api_token (account_id, token_hash, hint, created_at, last_client_version) VALUES (1, x'01', 'h', 1, ?)", "1\"\\\n} 7")
	var text strings.Builder
	if err := f.report().WriteText(&text); err != nil {
		t.Fatal(err)
	}
	got := parseExposition(t, text.String())
	for key, want := range map[string]float64{
		`jobboard_requests_total{class="write"}`:                     1,
		`jobboard_request_errors_total{class="write",kind="client"}`: 1,
		`jobboard_request_errors_total{class="write",kind="server"}`: 0,
		`jobboard_claim_next_waiting`:                                0,
		`jobboard_claim_next_answer_seconds_bucket{le="0.01"}`:       0,
		`jobboard_claim_next_answer_seconds_bucket{le="0.025"}`:      1,
		`jobboard_claim_next_answer_seconds_bucket{le="10"}`:         1,
		`jobboard_claim_next_answer_seconds_bucket{le="+Inf"}`:       2,
		`jobboard_claim_next_answer_seconds_sum`:                     20.02,
		`jobboard_claim_next_answer_seconds_count`:                   2,
		`jobboard_lost_claim_races_total`:                            1,
		`jobboard_stale_claims_total`:                                1,
		`jobboard_stale_claims_last_hour`:                            1,
		`jobboard_review_tickets`:                                    0,
		`jobboard_review_oldest_age_seconds`:                         0,
		`jobboard_enrollments_total`:                                 1,
		`jobboard_failed_sign_ins_total`:                             1,
		`jobboard_github_budget_remaining`:                           4321,
		`jobboard_last_backup_age_seconds`:                           90,
		`jobboard_client_version_tokens{version="1\"\\\n} 7"}`:       1,
	} {
		if value, ok := got[key]; !ok || value != want {
			t.Errorf("%s = %v (present %v), want %v", key, value, ok, want)
		}
	}
}

func TestExpositionLeavesOutWhatIsUnknown(t *testing.T) {
	var text strings.Builder
	if err := newFixture(t).report().WriteText(&text); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jobboard_github_budget_remaining", "jobboard_last_backup_age_seconds"} {
		if strings.Contains(text.String(), name) {
			t.Errorf("%s is reported without a value", name)
		}
	}
}
