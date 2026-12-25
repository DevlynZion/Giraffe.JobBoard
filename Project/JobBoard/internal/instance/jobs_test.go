package instance

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const outageGrace = 20 * time.Second

type simulated struct {
	t   *testing.T
	st  *store.Store
	clk *instancesvc.Service
	now time.Time
}

func (s *simulated) boot() {
	s.t.Helper()
	s.clk = instancesvc.New(s.st)
	s.clk.Now = func() time.Time { return s.now }
	if _, err := s.clk.Init(context.Background(), instancesvc.ProfileSolo, "Home"); err != nil {
		s.t.Fatal(err)
	}
}

func (s *simulated) setGrace(grace time.Duration) {
	s.t.Helper()
	s.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('grace_period_ms', ?, 1)`, strconv.FormatInt(grace.Milliseconds(), 10))
}

func (s *simulated) pass(seconds int) {
	s.t.Helper()
	ticks := make(chan time.Time)
	sched := scheduler.New(s.clk)
	sched.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	sched.Ticks = ticks
	at := make(chan time.Time, 1)
	sched.Now = func() time.Time { return <-at }
	pipeline := write.New(s.st, func() time.Time { return s.now })
	deps := Deps{Store: s.st, Pipeline: pipeline, Tickets: ticket.New(s.st, pipeline, s.clk.NowITime)}
	for _, job := range slices.Concat(claimJobs(deps), ticketJobs(deps), accountJobs(deps)) {
		if err := sched.Register(job); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := sched.Start(context.Background()); err != nil {
		s.t.Fatal(err)
	}
	wall := s.now
	for range seconds {
		wall = wall.Add(time.Second)
		at <- wall
		ticks <- wall
	}
	if err := sched.Stop(context.Background()); err != nil {
		s.t.Fatal(err)
	}
	s.now = wall
}

func (s *simulated) exec(query string, args ...any) int64 {
	s.t.Helper()
	res, err := s.st.Task.Writer.Exec(query, args...)
	if err != nil {
		s.t.Fatalf("%s: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (s *simulated) claims() int {
	s.t.Helper()
	var n int
	if err := s.st.Task.Reader.QueryRow(`SELECT COUNT(*) FROM claim`).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func TestStaleClaimsJobRespectsGraceEveryThirtySeconds(t *testing.T) {
	jobs := claimJobs(Deps{})
	if len(jobs) != 1 || jobs[0].Name != "stale-claims" || jobs[0].Every != 30*time.Second || !jobs[0].RespectGrace {
		t.Errorf("claim jobs = %+v", jobs)
	}
}

func claimedBeforeOutage(t *testing.T, grace time.Duration) *simulated {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &simulated{t: t, st: st, now: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)}
	s.setGrace(grace)
	s.boot()
	alice := s.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('alice', 'alice', 'human', 1)`)
	robot := s.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('robot', 'robot', 'agent', 1)`)
	board := s.exec(`INSERT INTO board (key, name, default_branch, created_at, updated_at) VALUES ('GJ', 'GJ', 'main', 1, 1)`)
	s.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?1, ?2, 1), (?1, ?3, 1)`, board, alice, robot)
	s.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, 'stale_timeout_ms', '60000', 1)`, board)
	pipeline := write.New(st, func() time.Time { return s.now })
	itime := func() int64 { return s.clk.NowITime() }
	tickets := ticket.New(st, pipeline, itime)
	claims := claim.New(st, pipeline, tickets, itime)
	actor := func(id int64, kind auth.Kind, name string) ticket.Actor {
		return ticket.Actor{Principal: auth.Principal{AccountID: id, Kind: kind, Name: name, Scope: auth.ScopeFull}, Meta: write.Meta{Interface: write.InterfaceAPI}}
	}
	tk, err := tickets.Create(context.Background(), actor(alice, auth.KindHuman, "alice"), "GJ", ticket.Fields{Title: "Work", Column: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claims.Claim(context.Background(), actor(robot, auth.KindAgent, "robot"), tk.Ref, claim.Options{}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestThirtyMinuteOutageLosesNoClaim(t *testing.T) {
	s := claimedBeforeOutage(t, outageGrace)
	s.pass(45)
	before := s.clk.NowITime()
	s.now = s.now.Add(30 * time.Minute)
	s.boot()
	if got := s.clk.NowITime(); got != before {
		t.Errorf("the instance clock went from %d to %d while the instance was down", before, got)
	}
	s.pass(int(outageGrace/time.Second) - 5)
	if s.claims() != 1 {
		t.Fatal("the outage lost the claim during the grace period")
	}
	s.exec(`UPDATE claim SET last_seen_itime = ?`, s.clk.NowITime())
	s.pass(55)
	if s.claims() != 1 {
		t.Fatal("the claim was lost although its helper reconnected after the outage")
	}
	s.pass(45)
	if s.claims() != 0 {
		t.Error("a claim that stays silent after the outage did not go stale")
	}
}

func TestClaimDueDuringTheGracePeriodGoesStaleOnlyAfterIt(t *testing.T) {
	const grace = 2 * time.Minute
	s := claimedBeforeOutage(t, grace)
	s.pass(45)
	s.boot()
	s.pass(int(grace/time.Second) - 5)
	if s.claims() != 1 {
		t.Fatal("a claim that was due went stale during the grace period")
	}
	s.pass(45)
	if s.claims() != 0 {
		t.Error("the due claim did not go stale after the grace period")
	}
}

func TestAutoCloseJobRespectsGraceEveryMinute(t *testing.T) {
	jobs := ticketJobs(Deps{})
	if len(jobs) != 1 || jobs[0].Name != "auto-close" || jobs[0].Every != time.Minute || !jobs[0].RespectGrace {
		t.Errorf("ticket jobs = %+v", jobs)
	}
}

func TestLongOutageClosesNoTicketEarly(t *testing.T) {
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &simulated{t: t, st: st, now: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)}
	s.setGrace(outageGrace)
	s.boot()
	board := s.exec(`INSERT INTO board (key, name, default_branch, created_at, updated_at) VALUES ('GJ', 'GJ', 'main', 1, 1)`)
	s.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, 'auto_close_after_ms', '60000', 1)`, board)
	s.pass(int(outageGrace/time.Second) + 10)
	before := s.clk.NowITime()
	insert := `INSERT INTO ticket (board_id, number, title, stage, rank, done_itime, created_at, updated_at) VALUES (?, ?, 'Done', 'done', ?, ?, 1, 1)`
	s.exec(insert, board, 1, "a0", before-50_000)
	s.exec(insert, board, 2, "a1", before)
	s.exec(insert, board, 3, "a2", before)
	closed := func() int {
		t.Helper()
		var n int
		if err := st.Task.Reader.QueryRow(`SELECT COUNT(*) FROM ticket WHERE closed = 1`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	s.now = s.now.Add(10 * 24 * time.Hour)
	s.boot()
	if got := s.clk.NowITime(); got != before {
		t.Errorf("the instance clock went from %d to %d while the instance was down", before, got)
	}
	s.pass(int(outageGrace/time.Second) - 5)
	if n := closed(); n != 0 {
		t.Fatalf("%d tickets closed during the grace period", n)
	}
	s.pass(10)
	if n := closed(); n != 1 {
		t.Fatalf("closed after the grace period = %d, want only the ticket whose running time is up", n)
	}
	s.pass(100)
	if n := closed(); n != 3 {
		t.Errorf("closed once the period has run = %d, want 3", n)
	}
}

func TestIdleAgentsJobRespectsGraceEveryHour(t *testing.T) {
	jobs := accountJobs(Deps{})
	if len(jobs) != 1 || jobs[0].Name != "idle-agents" || jobs[0].Every != time.Hour || !jobs[0].RespectGrace {
		t.Errorf("account jobs = %+v", jobs)
	}
}

func TestLongOutageDisablesNoAgentEarly(t *testing.T) {
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &simulated{t: t, st: st, now: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)}
	s.setGrace(outageGrace)
	s.boot()
	day := (24 * time.Hour).Milliseconds()
	s.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('agent_idle_after_ms', '86400000', 1)`)
	insert := `INSERT INTO account (name, name_skeleton, kind, last_active_itime, created_at) VALUES (?1, ?1, 'agent', ?2, 1)`
	s.exec(insert, "idle", -day)
	s.exec(insert, "recent", 0)
	disabled := func() int {
		t.Helper()
		var n int
		if err := st.Task.Reader.QueryRow(`SELECT COUNT(*) FROM account WHERE state = 'disabled'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	s.pass(5)
	s.now = s.now.Add(30 * 24 * time.Hour)
	s.boot()
	s.pass(int(outageGrace/time.Second) - 5)
	if n := disabled(); n != 0 {
		t.Fatalf("%d agents disabled during the grace period", n)
	}
	s.pass(10)
	if n := disabled(); n != 1 {
		t.Errorf("disabled after the grace period = %d, want only the agent whose running time is up", n)
	}
}

func TestRetentionJobRunsEveryTenMinutesWithoutWaitingForGrace(t *testing.T) {
	jobs := retentionJobs(Deps{})
	if len(jobs) != 1 || jobs[0].Name != "retention" || jobs[0].Every != 10*time.Minute || jobs[0].RespectGrace {
		t.Errorf("retention jobs = %+v", jobs)
	}
}

func TestClearoutPurgeJobRespectsGraceEveryTenMinutes(t *testing.T) {
	jobs := clearoutJobs(Deps{})
	if len(jobs) != 1 || jobs[0].Name != "clearout-purge" || jobs[0].Every != 10*time.Minute || !jobs[0].RespectGrace {
		t.Errorf("clear-out jobs = %+v", jobs)
	}
}
