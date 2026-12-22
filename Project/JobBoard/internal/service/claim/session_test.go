package claim

import (
	"context"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var later = start.Add(3 * time.Minute)

type sessionFixture struct {
	*fixture
	sessions *Sessions
}

func newSessionFixture(t *testing.T) *sessionFixture {
	t.Helper()
	f := newFixture(t)
	pipeline := write.New(f.st, func() time.Time { return later })
	return &sessionFixture{fixture: f, sessions: NewSessions(f.st, pipeline, func() int64 { return f.itime })}
}

func (f *sessionFixture) state(id string) Session {
	f.t.Helper()
	s, err := f.sessions.State(context.Background(), f.robot, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *sessionFixture) heartbeat(p auth.Principal, id string) error {
	_, err := f.sessions.Heartbeat(context.Background(), p, id)
	return err
}

func (f *sessionFixture) lastSeen(table string, tk ticket.Ticket) (itime, at int64) {
	f.t.Helper()
	f.scan(`SELECT COALESCE(last_seen_itime, 0), COALESCE(last_seen_at, 0) FROM `+table+` WHERE ticket_id = ?`, []any{tk.ID}, &itime, &at)
	return itime, at
}

func (f *sessionFixture) recorded() int64 {
	f.t.Helper()
	return f.count(`SELECT (SELECT COUNT(*) FROM activity) + (SELECT COUNT(*) FROM board_event) + (SELECT COUNT(*) FROM idempotency_key) + (SELECT SUM(revision) FROM ticket)`)
}

func TestAHeartbeatMovesOnlyLastSeen(t *testing.T) {
	f := newSessionFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('heartbeat_interval_ms', '60000', 1)`)
	f.setting("stale_timeout_ms", "600000")
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.robot, tk, Options{})
	before := f.recorded()
	f.itime = 9000
	got, err := f.sessions.Heartbeat(context.Background(), f.robot, c.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Interval != time.Minute || got.StaleTimeout != 10*time.Minute {
		t.Errorf("heartbeat = %+v, want the instance interval and the board's stale timeout", got)
	}
	if itime, at := f.lastSeen("claim", tk); itime != 9000 || at != later.UnixMilli() {
		t.Errorf("last seen = %d/%d", itime, at)
	}
	if after := f.recorded(); after != before {
		t.Errorf("activity, events, request keys and revisions = %d, want %d", after, before)
	}
	f.itime = 8000
	if err := f.heartbeat(f.robot, c.SessionID); err != nil {
		t.Fatal(err)
	}
	if itime, _ := f.lastSeen("claim", tk); itime != 9000 {
		t.Errorf("last seen went back to %d", itime)
	}
}

func TestAHeartbeatOfAReviewSessionTouchesOnlyTheReviewClaim(t *testing.T) {
	f := newSessionFixture(t)
	tk := f.create(ticket.Review, "Work")
	session := f.reviewed(tk, f.other, f.robot)
	f.itime = 9000
	if err := f.heartbeat(f.robot, session); err != nil {
		t.Fatal(err)
	}
	if itime, at := f.lastSeen("review_claim", tk); itime != 9000 || at != later.UnixMilli() {
		t.Errorf("review claim last seen = %d/%d", itime, at)
	}
	if itime, at := f.lastSeen("claim", tk); itime != 0 || at != 0 {
		t.Errorf("the review hold was touched: %d/%d", itime, at)
	}
	if s := f.state(session); s.Kind != KindReview || !s.Active() || !s.LastSeenAt.Equal(later) {
		t.Errorf("state = %+v", s)
	}
}

func TestAHeartbeatForAnEndedSessionTellsWhy(t *testing.T) {
	for reason, code := range map[string]contract.Code{
		EndTakenOver:        contract.TakenOver,
		EndStale:            contract.Stale,
		EndReleased:         contract.NotFound,
		"review":            contract.NotFound,
		EndDone:             contract.NotFound,
		EndApproved:         contract.NotFound,
		"changes_requested": contract.NotFound,
		EndSessionEnded:     contract.NotFound,
		"epoch":             contract.NotFound,
	} {
		t.Run(reason, func(t *testing.T) {
			f := newSessionFixture(t)
			tk := f.create(ticket.Ready, "Work")
			c := f.mustClaim(f.robot, tk, Options{})
			f.exec(`UPDATE agent_session SET ended_at = 7, end_reason = ? WHERE public_id = ?`, reason, c.SessionID)
			f.itime = 9000
			if d := wantCode(t, f.heartbeat(f.robot, c.SessionID), code); d.EndReason != reason {
				t.Errorf("end reason = %q, want %q", d.EndReason, reason)
			}
			if itime, _ := f.lastSeen("claim", tk); itime != 5000 {
				t.Errorf("an ended session moved last seen to %d", itime)
			}
		})
	}
}

func TestAnOldSessionDoesNotKeepANewClaimAlive(t *testing.T) {
	f := newSessionFixture(t)
	tk := f.create(ticket.Ready, "Work")
	old := f.mustClaim(f.robot, tk, Options{})
	if _, err := f.release(f.robot, tk, ""); err != nil {
		t.Fatal(err)
	}
	f.mustClaim(f.robot, tk, Options{})
	f.itime = 9000
	if d := wantCode(t, f.heartbeat(f.robot, old.SessionID), contract.NotFound); d.EndReason != EndReleased {
		t.Errorf("end reason = %q", d.EndReason)
	}
	if itime, _ := f.lastSeen("claim", tk); itime != 5000 {
		t.Errorf("the new claim was seen at %d", itime)
	}
	if s := f.state(old.SessionID); s.Active() || !s.LastSeenAt.IsZero() || s.EndReason != EndReleased || !s.EndedAt.Equal(start) {
		t.Errorf("state = %+v", s)
	}
}

func TestAnActiveSessionWithoutAClaimGetsNoHeartbeat(t *testing.T) {
	f := newSessionFixture(t)
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.robot, tk, Options{})
	f.exec(`UPDATE claim SET agent_session_id = NULL WHERE ticket_id = ?`, tk.ID)
	wantCode(t, f.heartbeat(f.robot, c.SessionID), contract.NotFound)
}

func TestEndingASessionKeepsTheClaim(t *testing.T) {
	f := newSessionFixture(t)
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.robot, tk, Options{})
	if s := f.state(c.SessionID); s.ID != c.SessionID || s.Ticket != tk.Ref || s.Kind != KindClaim || !s.Active() || !s.LastSeenAt.Equal(start) || s.EndReason != "" {
		t.Errorf("state = %+v", s)
	}
	before := f.recorded()
	f.itime = 9000
	for range 2 {
		s, err := f.sessions.End(context.Background(), f.robot, c.SessionID, EndSessionEnded)
		if err != nil {
			t.Fatal(err)
		}
		if s.Active() || s.EndReason != EndSessionEnded || !s.EndedAt.Equal(later) || s != f.state(c.SessionID) {
			t.Errorf("ended = %+v, state = %+v", s, f.state(c.SessionID))
		}
	}
	if itime, at := f.lastSeen("claim", tk); itime != 5000 || at != start.UnixMilli() {
		t.Errorf("last seen = %d/%d, want it unchanged", itime, at)
	}
	if after := f.recorded(); after != before {
		t.Errorf("activity, events, request keys and revisions = %d, want %d", after, before)
	}
	if got := f.show(tk); got.Column != ticket.InProgress || got.Claim == nil || got.Claim.Holder != "robot" {
		t.Errorf("ticket = %+v", got)
	}
	if d := wantCode(t, f.heartbeat(f.robot, c.SessionID), contract.NotFound); d.EndReason != EndSessionEnded {
		t.Errorf("end reason = %q", d.EndReason)
	}
}

func TestEndingAnEndedSessionKeepsItsReason(t *testing.T) {
	f := newSessionFixture(t)
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.robot, tk, Options{})
	if _, err := f.release(f.robot, tk, ""); err != nil {
		t.Fatal(err)
	}
	s, err := f.sessions.End(context.Background(), f.robot, c.SessionID, EndSessionEnded)
	if err != nil || s.EndReason != EndReleased || !s.EndedAt.Equal(start) {
		t.Errorf("ended = %+v, %v", s, err)
	}
	f.wantEnded(c.SessionID, EndReleased)
}

func TestWhoMayUseASession(t *testing.T) {
	f := newSessionFixture(t)
	c := f.mustClaim(f.robot, f.create(ticket.Ready, "Work"), Options{})
	for _, tc := range []struct {
		name string
		p    auth.Principal
		id   string
		code contract.Code
	}{
		{"another agent", f.other, c.SessionID, contract.Forbidden},
		{"a human", f.alice, c.SessionID, contract.Forbidden},
		{"nobody", auth.Principal{}, c.SessionID, contract.IdentityNotResolved},
		{"unknown session", f.robot, "missing", contract.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.sessions.State(context.Background(), tc.p, tc.id)
			wantCode(t, err, tc.code)
			wantCode(t, f.heartbeat(tc.p, tc.id), tc.code)
			_, err = f.sessions.End(context.Background(), tc.p, tc.id, EndSessionEnded)
			wantCode(t, err, tc.code)
		})
	}
	for _, reason := range []string{"", EndReleased} {
		_, err := f.sessions.End(context.Background(), f.robot, c.SessionID, reason)
		if d := wantCode(t, err, contract.InvalidInput); d.Field != FieldReason {
			t.Errorf("field = %q", d.Field)
		}
	}
	if !f.state(c.SessionID).Active() {
		t.Error("a refused call ended the session")
	}
}
