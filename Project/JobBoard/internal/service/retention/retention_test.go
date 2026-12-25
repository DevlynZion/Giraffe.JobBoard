package retention

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const day = 24 * time.Hour

var now = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t   *testing.T
	st  *store.Store
	svc *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	clock := func() time.Time { return now }
	pipeline := write.New(st, clock)
	f := &fixture{t: t, st: st, svc: New(st, pipeline, settings.New(st, pipeline))}
	f.svc.Now = clock
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1)`)
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'One', 1, 1), (2, 'QK', 'Two', 1, 1)`)
	f.exec(`INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES (1, 1, 1, 'Work', 'a0', 1, 1), (2, 1, 2, 'More', 'a1', 1, 1)`)
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) run() bool {
	f.t.Helper()
	more, err := f.svc.Run(context.Background(), 0)
	if err != nil {
		f.t.Fatalf("Run: %v", err)
	}
	return more
}

func (f *fixture) drain() {
	f.t.Helper()
	for range 100 {
		if !f.run() {
			return
		}
	}
	f.t.Fatal("the job never finished")
}

func (f *fixture) events(board, from, to int64, at time.Time) {
	f.t.Helper()
	f.exec(`WITH RECURSIVE n (seq) AS (SELECT ?2 UNION ALL SELECT seq + 1 FROM n WHERE seq < ?3)
		INSERT INTO board_event (board_id, seq, at, entity, entity_id, change) SELECT ?1, seq, ?4, 'ticket', 1, '{}' FROM n`, board, from, to, at.UnixMilli())
	f.exec(`UPDATE board SET event_seq = ? WHERE id = ?`, to, board)
}

func (f *fixture) wantEvents(board, oldest, n int64) {
	f.t.Helper()
	gotOldest := f.count(`SELECT COALESCE(MIN(seq), 0) FROM board_event WHERE board_id = ?`, board)
	got := f.count(`SELECT COUNT(*) FROM board_event WHERE board_id = ?`, board)
	if gotOldest != oldest || got != n {
		f.t.Errorf("board %d keeps %d events from %d, want %d from %d", board, got, gotOldest, n, oldest)
	}
}

func (f *fixture) securityEvent(name string, at time.Time) {
	f.t.Helper()
	err := f.st.SecurityWrite(context.Background(), func(sec *store.Security) error {
		return sec.AppendEvent(context.Background(), store.SecurityEvent{At: at, Event: name})
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) securityEvents() string {
	f.t.Helper()
	var names []string
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		for _, ev := range events {
			names = append(names, ev.Event)
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Join(names, " ")
}

func TestRowsAreKeptUpToTheirLimitAndPrunedJustPastIt(t *testing.T) {
	for name, c := range map[string]struct {
		age    time.Duration
		insert string
	}{
		"idempotency_key": {day, `INSERT INTO idempotency_key (account_id, request_key, request_hash, status, response, created_at) VALUES (1, ?1, x'00', 200, 'null', ?2)`},
		"agent_session":   {30 * day, `INSERT INTO agent_session (public_id, account_id, ticket_id, kind, started_at, ended_at, end_reason) VALUES (?1, 1, 1, 'claim', 1, ?2, 'done')`},
		"web_session":     {30 * day, `INSERT INTO web_session (session_hash, account_id, epoch, created_at, expires_at) VALUES (CAST(?1 AS BLOB), 1, 1, 1, ?2)`},
		"step_up":         {30 * day, `INSERT INTO step_up (public_id, requested_by, action, params, description, epoch, created_at, expires_at) VALUES (?1, 1, 'x', '{}', 'x', 1, 1, ?2)`},
		"invitation":      {30 * day, `INSERT INTO invitation (code_hash, kind, created_at, expires_at) VALUES (CAST(?1 AS BLOB), 'invite', 1, ?2)`},
		"cli_signin":      {30 * day, `INSERT INTO cli_signin (public_id, poll_secret_hash, user_code, created_at, expires_at) VALUES (?1, x'00', 'x', 1, ?2)`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			limit := now.Add(-c.age).UnixMilli()
			f.exec(c.insert, "outside", limit-1)
			f.exec(c.insert, "at the limit", limit)
			f.exec(c.insert, "inside", limit+1)
			if f.run() {
				t.Error("one pruned row reported more work")
			}
			if n := f.count(`SELECT COUNT(*) FROM ` + name); n != 2 {
				t.Errorf("rows kept = %d, want 2", n)
			}
			f.svc.Now = func() time.Time { return now.Add(time.Millisecond) }
			f.run()
			if n := f.count(`SELECT COUNT(*) FROM ` + name); n != 1 {
				t.Errorf("rows kept a millisecond later = %d, want 1", n)
			}
		})
	}
}

func TestSessionsInUseAreKept(t *testing.T) {
	f := newFixture(t)
	old := now.Add(-365 * day).UnixMilli()
	insert := `INSERT INTO agent_session (id, public_id, account_id, ticket_id, kind, started_at, ended_at, end_reason) VALUES (?1, 's' || ?1, 1, ?2, ?3, ?4, ?5, ?6)`
	f.exec(insert, 1, 1, "claim", old, nil, nil)
	f.exec(insert, 2, 1, "claim", old, old, "session_ended")
	f.exec(insert, 3, 2, "review", old, old, "session_ended")
	f.exec(insert, 4, 1, "claim", old, old, "stale")
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, agent_session_id, epoch, claimed_at) VALUES (1, 1, 1, 'claim', 2, 1, 1)`)
	f.exec(`INSERT INTO review_claim (ticket_id, board_id, account_id, agent_session_id, epoch, claimed_at) VALUES (2, 1, 1, 3, 1, 1)`)

	f.run()
	if n := f.count(`SELECT COUNT(*) FROM agent_session WHERE id IN (1, 2, 3)`); n != 3 {
		t.Errorf("kept %d of the open session and the two a claim names, want 3", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM agent_session WHERE id = 4`); n != 0 {
		t.Error("an old ended session no claim names was kept")
	}

	f.exec(`DELETE FROM claim`)
	f.exec(`DELETE FROM review_claim`)
	f.run()
	if n := f.count(`SELECT COUNT(*) FROM agent_session`); n != 1 {
		t.Errorf("sessions once the claims ended = %d, want only the open one", n)
	}
}

func TestATakenOverSessionIsKeptUntilTheNewClaimEnds(t *testing.T) {
	f := newFixture(t)
	old := now.Add(-60 * day).UnixMilli()
	insert := `INSERT INTO agent_session (id, public_id, account_id, ticket_id, kind, started_at, ended_at, end_reason) VALUES (?1, 's' || ?1, 1, 1, 'review', 1, ?2, ?3)`
	f.exec(insert, 1, old, "taken_over")
	f.exec(insert, 2, old-1, "taken_over")
	f.exec(insert, 3, old, "stale")
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (1, 1, 1, 'claim', 1, ?)`, old)
	f.run()
	if n := f.count(`SELECT COUNT(*) FROM agent_session`); n != 1 || f.count(`SELECT id FROM agent_session`) != 1 {
		t.Errorf("sessions kept = %d, want only the one the live claim took over", n)
	}
	f.exec(`UPDATE claim SET kind = 'review_hold'`)
	f.run()
	if n := f.count(`SELECT COUNT(*) FROM agent_session`); n != 0 {
		t.Error("the taken-over session was kept after the claim became a review hold")
	}
}

func TestPruningAWebSessionKeepsWhatRefersToIt(t *testing.T) {
	f := newFixture(t)
	old := now.Add(-31 * day).UnixMilli()
	f.exec(`INSERT INTO web_session (id, account_id, session_hash, epoch, created_at, expires_at) VALUES (1, 1, x'01', 1, 1, ?)`, old)
	f.exec(`INSERT INTO activity (id, board_id, ticket_id, at, actor_id, interface, session_id, action) VALUES (1, 1, 1, 1, 1, 'web', 1, 'ticket.create')`)
	f.exec(`INSERT INTO invitation (id, kind, code_hash, created_at, expires_at, used_at, used_by_account_id) VALUES (1, 'invite', x'02', 1, ?, 1, 1)`, old)
	f.exec(`UPDATE account SET invited_via = 1 WHERE id = 1`)
	f.run()
	if n := f.count(`SELECT COUNT(*) FROM web_session`) + f.count(`SELECT COUNT(*) FROM invitation`); n != 0 {
		t.Errorf("%d expired rows were kept", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE id = 1 AND session_id IS NULL`); n != 1 {
		t.Error("the activity entry of the pruned session is gone or still names it")
	}
	if n := f.count(`SELECT COUNT(*) FROM account WHERE id = 1 AND invited_via IS NULL`); n != 1 {
		t.Error("the invited account is gone or still names the pruned invitation")
	}
	if n := f.count(`SELECT COUNT(*) FROM activity`) + f.count(`SELECT COUNT(*) FROM board_event`); n != 1 {
		t.Errorf("activity entries and events = %d, want only the one from before: pruning records nothing", n)
	}
}

func TestBoardEventsAreKeptForADay(t *testing.T) {
	f := newFixture(t)
	limit := now.Add(-day)
	f.events(1, 1, 5, limit.Add(-time.Millisecond))
	f.events(1, 6, 6, limit)
	f.events(1, 7, 7, limit.Add(time.Millisecond))
	f.events(2, 1, 3, limit.Add(-time.Hour))
	f.run()
	f.wantEvents(1, 6, 2)
	f.wantEvents(2, 0, 0)
	if head := f.count(`SELECT event_seq FROM board WHERE id = 2`); head != 3 {
		t.Errorf("event sequence after pruning = %d, want 3", head)
	}
}

func TestBoardEventsLeaveNoGapWhenTheClockWentBack(t *testing.T) {
	f := newFixture(t)
	f.events(1, 1, 2, now.Add(-day-time.Hour))
	f.events(1, 3, 4, now.Add(-day+time.Minute))
	f.events(1, 5, 5, now.Add(-day-time.Minute))
	f.events(1, 6, 8, now)
	f.run()
	f.wantEvents(1, 6, 3)
}

func (f *fixture) head(board, seq int64) {
	f.t.Helper()
	f.exec(`UPDATE board SET event_seq = ? WHERE id = ?`, seq, board)
}

func TestTheNewestHundredThousandEventsPerBoardAreKept(t *testing.T) {
	f := newFixture(t)
	f.events(1, 1, 2600, now)
	f.head(1, 102_500)
	f.events(2, 1, 10, now)
	f.head(2, 100_000)
	if !f.run() {
		t.Error("a full batch reported no more work")
	}
	f.wantEvents(1, 1001, 1600)
	f.drain()
	f.wantEvents(1, 2501, 100)
	f.wantEvents(2, 1, 10)

	f.head(2, 100_001)
	f.drain()
	f.wantEvents(2, 2, 9)
}

func TestTheStricterBoardEventLimitWins(t *testing.T) {
	f := newFixture(t)
	f.events(1, 1, 1500, now.Add(-2*day))
	f.events(1, 1501, 1600, now)
	f.head(1, 100_500)
	f.events(2, 1, 100, now.Add(-2*day))
	f.events(2, 101, 600, now)
	f.head(2, 100_500)
	f.drain()
	f.wantEvents(1, 1501, 100)
	f.wantEvents(2, 501, 100)
}

func TestLargeBacklogsGoInBatches(t *testing.T) {
	f := newFixture(t)
	f.exec(`WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2500)
		INSERT INTO idempotency_key (account_id, request_key, request_hash, status, response, created_at) SELECT 1, 'k' || i, x'00', 200, 'null', 1 FROM n`)
	for _, want := range []int64{1500, 500, 0} {
		more := f.run()
		n := f.count(`SELECT COUNT(*) FROM idempotency_key`)
		if n != want || more != (want != 0) {
			t.Errorf("after a run: %d keys and more = %v, want %d and %v", n, more, want, want != 0)
		}
	}
}

func TestSecurityEventsAreKeptForAYearByDefault(t *testing.T) {
	f := newFixture(t)
	limit := now.Add(-365 * day)
	f.securityEvent("outside", limit.Add(-time.Millisecond))
	f.securityEvent("limit", limit)
	f.securityEvent("inside", limit.Add(time.Millisecond))
	if f.run() {
		t.Error("one pruned event reported more work")
	}
	if got := f.securityEvents(); got != "limit inside" {
		t.Errorf("events kept = %q, want the ones at and inside the limit", got)
	}
}

func TestSecurityEventsFollowTheSetting(t *testing.T) {
	f := newFixture(t)
	f.securityEvent("two-days", now.Add(-2*day))
	f.securityEvent("today", now)
	f.run()
	if got := f.securityEvents(); got != "two-days today" {
		t.Fatalf("events kept by default = %q", got)
	}
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('security_log_retention_ms', '86400000', 1)`)
	f.run()
	if got := f.securityEvents(); got != "today" {
		t.Errorf("events kept for one day = %q, want today", got)
	}
}

func TestSecurityEventBacklogGoesInBatches(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.Security.Writer.Exec(`WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1200)
		INSERT INTO security_event (at, event) SELECT i, 'old' FROM n`); err != nil {
		t.Fatal(err)
	}
	f.securityEvent("today", now)
	if !f.run() {
		t.Error("a full batch reported no more work")
	}
	if n := len(strings.Fields(f.securityEvents())); n != 201 {
		t.Errorf("events after one run = %d, want 201", n)
	}
	if f.run() {
		t.Error("the last batch reported more work")
	}
	if got := f.securityEvents(); got != "today" {
		t.Errorf("events after two runs = %q, want today", got)
	}
}

func TestAFailingTableDoesNotStopTheOthers(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO idempotency_key (account_id, request_key, request_hash, status, response, created_at) VALUES (1, 'old', x'00', 200, 'null', 1)`)
	f.exec(`INSERT INTO invitation (code_hash, kind, created_at, expires_at) VALUES (x'01', 'invite', 1, 1)`)
	f.events(1, 1, 1, now.Add(-2*day))
	f.events(2, 1, 1, now.Add(-2*day))
	f.securityEvent("old", now.Add(-400*day))
	f.exec(`CREATE TRIGGER keep_keys BEFORE DELETE ON idempotency_key BEGIN SELECT RAISE(ABORT, 'no'); END`)
	f.exec(`CREATE TRIGGER keep_events BEFORE DELETE ON board_event WHEN OLD.board_id = 1 BEGIN SELECT RAISE(ABORT, 'no'); END`)

	_, err := f.svc.Run(context.Background(), 0)
	if err == nil || !strings.Contains(err.Error(), "prune idempotency_key") || !strings.Contains(err.Error(), "events of board 1") {
		t.Errorf("error = %v, want both failures named", err)
	}
	f.wantEvents(1, 1, 1)
	f.wantEvents(2, 0, 0)
	if n := f.count(`SELECT COUNT(*) FROM invitation`); n != 0 {
		t.Error("the expired invitation was kept")
	}
	if got := f.securityEvents(); got != "" {
		t.Errorf("security events kept = %q, want none", got)
	}
}

func TestStopsWhenCancelled(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO invitation (code_hash, kind, created_at, expires_at) VALUES (x'01', 'invite', 1, 1)`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if more, err := f.svc.Run(ctx, 0); err == nil || more {
		t.Errorf("Run with a cancelled context = %v, %v; want an error and no more work", more, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM invitation`); n != 1 {
		t.Error("a cancelled run pruned a row")
	}
}
