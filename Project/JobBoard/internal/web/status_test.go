package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

var statusNow = time.Date(2026, 6, 29, 9, 0, 0, 0, time.UTC)

type parked int

func (p parked) ParkedClaimNext() int { return int(p) }

func newStatusFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	registry := metrics.NewRegistry(func() time.Time { return statusNow })
	f.site.deps.Metrics = metrics.NewService(f.store, registry)
	f.site.deps.Metrics.Now = func() time.Time { return statusNow }
	f.site.deps.Maintenance = instance.NewMaintenance(f.store, f.pipeline, f.stepUps)
	f.robot()
	f.exec(`UPDATE instance SET created_at = ?`, statusNow.Add(-time.Hour).UnixMilli())
	return f
}

func (f *fixture) wantStatus(name string, wanted, unwanted []string) {
	f.t.Helper()
	got := f.get("/status")
	if got.status != http.StatusOK {
		f.t.Fatalf("%s: status %d body %s", name, got.status, got.body)
	}
	text := plainText(got.body)
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			f.t.Errorf("%s: no %q in\n%s", name, want, text)
		}
	}
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			f.t.Errorf("%s: %q in\n%s", name, bad, text)
		}
	}
	if problems := inlineProblems(got.body); len(problems) != 0 {
		f.t.Errorf("%s: inline code: %v", name, problems)
	}
	wantPageHeaders(f.t, name, got.header)
}

func TestStatusOfANewInstance(t *testing.T) {
	f := newStatusFixture(t)
	f.wantStatus("new", []string{
		"Instance status", "Name test", "Profile solo", "Health OK", "Maintenance mode Off", "Epoch 1", "Last successful backup None yet",
		"Agents waiting for claim-next 0", "Tickets waiting in Review 0", "Stale claims in the last hour 0", "GitHub budget remaining Not known yet",
		"Counted since 2026-06-29 09:00 UTC.", "Failed sign-ins 0", "No claim-next has been answered yet.", "No client has connected with a valid token yet.",
	}, []string{"needs attention", "restored", "is on"})
}

func TestStatusShowsTheMeasures(t *testing.T) {
	f := newStatusFixture(t)
	registry := f.site.deps.Metrics.Registry()
	f.site.deps.Metrics.Waiting = parked(4)
	for _, status := range []int{200, 200, 404, 500} {
		registry.Request(metrics.ClassRead, status)
	}
	registry.Request(metrics.ClassLongPoll, 200)
	registry.ClaimNextAnswered(4 * time.Millisecond)
	registry.ClaimNextAnswered(2 * time.Second)
	registry.StaleClaim()
	for range 2 {
		registry.LostClaimRace()
	}
	for range 3 {
		registry.Enrolled()
	}
	for range 5 {
		registry.SignInFailed()
	}
	f.addTicket(1, "One", ticket.Review, "a0")
	f.addTicket(2, "Two", ticket.Review, "a1")
	f.exec(`UPDATE ticket SET review_entered_at = ? - number * 3600000 WHERE stage = 'review'`, statusNow.UnixMilli())
	f.exec(`INSERT INTO backup (kind, path, started_at, finished_at, schema_version, epoch) VALUES ('manual', 'p', ?, ?, 1, 1)`, statusNow.Add(-30*time.Minute).UnixMilli(), statusNow.UnixMilli())
	f.exec(`INSERT INTO github_state (id, rate_limit, rate_remaining, rate_reset_at) VALUES (1, 5000, 4200, ?)`, statusNow.Add(time.Hour).UnixMilli())
	issued, err := f.tokens.Issue(context.Background(), 1, "laptop", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE api_token SET last_client_version = '1.2.3 <b>' WHERE id = ?`, issued.ID)
	f.wantStatus("busy", []string{
		"Last successful backup 2026-06-29 08:30 UTC (30 min ago)",
		"Agents waiting for claim-next 4",
		"Tickets waiting in Review 2, the longest since 2026-06-29 07:00 UTC (2 h ago)",
		"Stale claims in the last hour 1",
		"GitHub budget remaining 4200 of 5000 requests, renewed at 2026-06-29 10:00 UTC",
		"Lost claim races 2", "Stale claims 1", "Enrollments 3", "Failed sign-ins 5",
		"Reading 4 1 1", "Changes 0 0 0", "Waiting for work 1 0 0", "Live updates 0 0 0", "Unknown addresses 0 0 0",
		"Within 5ms 1", "Within 1s 1", "Within 3s 2", "Within 10s 2", "In all 2, on average in 1002.0 ms",
		"Version Tokens 1.2.3 &lt;b&gt; 1",
	}, nil)
}

func TestStatusNotices(t *testing.T) {
	f := newStatusFixture(t)
	f.exec(`UPDATE instance SET created_at = ?, maintenance = 1, epoch = 3, restored_at = ?`, statusNow.Add(-72*time.Hour).UnixMilli(), statusNow.Add(-24*time.Hour).UnixMilli())
	f.exec(`UPDATE web_session SET epoch = 3`)
	f.wantStatus("all", []string{
		"needs attention: The last successful backup is too old for the backup schedule.",
		"Maintenance mode is on: changes are refused",
		"This instance was restored from a backup on 2026-06-28 09:00 UTC, which started epoch 3.",
		"Health Degraded", "Maintenance mode On", "Epoch 3",
	}, nil)
}

func TestStatusNamesEveryHealthReasonAndRequestClass(t *testing.T) {
	reasons := []string{metrics.ReasonBackupOverdue, metrics.ReasonWriterStuck, metrics.ReasonStorageFailing, metrics.ReasonStoreUnreadable}
	page := statusPage{Report: metrics.Report{Health: metrics.Health{Status: metrics.StatusDegraded, Reasons: append(reasons, "new_reason")}}}
	got := page.Reasons()
	for i, reason := range reasons {
		if got[i] == reason {
			t.Errorf("no text for the reason %s", reason)
		}
	}
	if got[len(reasons)] != "new_reason" {
		t.Errorf("an unknown reason shows as %q", got[len(reasons)])
	}
	for _, c := range metrics.NewRegistry(nil).Counts().Requests {
		if page.ClassName(c.Class) == string(c.Class) {
			t.Errorf("no name for the request class %s", c.Class)
		}
	}
	if page.ClassName("new_class") != "new_class" {
		t.Errorf("an unknown class shows as %q", page.ClassName("new_class"))
	}
}
