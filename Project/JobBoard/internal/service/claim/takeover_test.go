package claim

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func (f *fixture) takeover(p auth.Principal, tk ticket.Ticket, confirm bool) (ticket.Ticket, error) {
	return f.svc.Takeover(context.Background(), f.actor(p), tk.Ref, confirm)
}

func (f *fixture) held(p auth.Principal, seen time.Duration) (ticket.Ticket, Claimed) {
	f.t.Helper()
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(p, tk, Options{Branch: "feat/work"})
	f.exec(`UPDATE claim SET last_seen_at = ? WHERE ticket_id = ?`, start.Add(-seen).UnixMilli(), tk.ID)
	return tk, c
}

func (f *fixture) wentStale(tk ticket.Ticket, p auth.Principal, ago time.Duration) {
	f.t.Helper()
	f.mustClaim(p, tk, Options{})
	f.staleRelease(tk, ago)
}

func (f *fixture) staleRelease(tk ticket.Ticket, ago time.Duration) {
	f.t.Helper()
	pipeline := write.New(f.st, func() time.Time { return start.Add(-ago) })
	if _, err := NewStaleReleaser(f.st, pipeline).Run(context.Background(), f.itime+(10*time.Hour).Milliseconds()); err != nil {
		f.t.Fatal(err)
	}
	if got := f.show(tk); got.Claim != nil || got.Column != ticket.Ready || !got.Attention {
		f.t.Fatalf("%s = column %s, claim %+v, attention %v; want it released as stale", tk.Ref, got.Column, got.Claim, got.Attention)
	}
}

func (f *fixture) takeoverEvents() []store.SecurityEvent {
	f.t.Helper()
	var found []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		for _, ev := range all {
			if ev.Event == EventTakeover {
				found = append(found, ev)
			}
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

func (f *fixture) wantTakenOverFrom(tk ticket.Ticket, want int64) {
	f.t.Helper()
	if got := f.count(`SELECT COALESCE(taken_over_from, 0) FROM claim WHERE ticket_id = ?`, tk.ID); got != want {
		f.t.Errorf("taken_over_from = %d, want %d", got, want)
	}
}

func (f *fixture) wantUntouched(tk ticket.Ticket, holder string) {
	f.t.Helper()
	if got := f.show(tk); got.Column != ticket.InProgress || got.Claim == nil || got.Claim.Holder != holder {
		f.t.Errorf("ticket in %s with claim %+v, want it still held by %s", got.Column, got.Claim, holder)
	}
	if n := f.count(`SELECT COUNT(*) FROM agent_session WHERE ended_at IS NOT NULL`); n != 0 {
		f.t.Errorf("ended sessions = %d, want 0", n)
	}
	if n := len(f.takeoverEvents()); n != 0 {
		f.t.Errorf("security events = %d, want 0", n)
	}
}

func TestATakeoverWarnsUntilItIsConfirmed(t *testing.T) {
	f := newFixture(t)
	tk, _ := f.held(f.robot, 3*time.Minute+20*time.Second)
	_, err := f.takeover(f.alice, tk, false)
	d := wantCode(t, err, contract.Conflict)
	if d.Warning != "robot is actively working on this, last heartbeat 3 min ago. Take over anyway?" {
		t.Errorf("warning = %q", d.Warning)
	}
	if d.Holder != "robot" || !d.Since.Equal(start) {
		t.Errorf("details = %+v, want robot since %v", d, start)
	}
	f.wantUntouched(tk, "robot")
}

func TestAHumanTakesOverALiveClaim(t *testing.T) {
	f := newFixture(t)
	tk, c := f.held(f.robot, 3*time.Minute)
	f.mustClaim(f.other, f.create(ticket.Ready, "Below it"), Options{})
	got, err := f.takeover(f.alice, tk, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Column != ticket.InProgress || got.Claim == nil || got.Claim.Holder != "alice" || got.Claim.Kind != KindClaim || got.Branch != "feat/work" || got.Revision != c.Ticket.Revision+1 {
		t.Errorf("ticket = %+v, claim %+v", got, got.Claim)
	}
	f.wantEnded(c.SessionID, EndTakenOver)
	f.wantTakenOverFrom(tk, f.robot.AccountID)
	if n := f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND agent_session_id IS NULL AND last_seen_itime IS NULL`, tk.ID); n != 1 {
		t.Error("the human's claim has a session or a heartbeat")
	}
	var message, from, to string
	f.scan(`SELECT message, old_value ->> 'holder', new_value ->> 'holder' FROM activity WHERE action = 'claim.takeover' AND ticket_id = ? AND actor_id = ?`, []any{tk.ID, f.alice.AccountID}, &message, &from, &to)
	if !strings.Contains(message, "Taken over from robot, inactive 3 min") || from != "robot" || to != "alice" {
		t.Errorf("history = %q, from %q to %q", message, from, to)
	}
	event := f.lastEvent("claim", tk)
	if holder, _ := event["claim"].(map[string]any); holder["holder"] != "alice" {
		t.Errorf("claim event = %v", event)
	}
	events := f.takeoverEvents()
	if len(events) != 1 {
		t.Fatalf("security events = %d, want 1", len(events))
	}
	ev := events[0]
	if ev.AccountID != f.alice.AccountID || ev.AccountName != "alice" || ev.BoardKey != "GJ" || ev.Interface != "api" || !ev.At.Equal(start) {
		t.Errorf("security event = %+v", ev)
	}
	if details := string(ev.Details); !strings.Contains(details, `"ticket":"`+tk.Ref+`"`) || !strings.Contains(details, `"from":"robot"`) || !strings.Contains(details, `"inactive_minutes":3`) {
		t.Errorf("details = %s", details)
	}
	if got.Rank != c.Ticket.Rank {
		t.Errorf("rank = %q, want the ticket to keep its place at %q", got.Rank, c.Ticket.Rank)
	}
}

func TestAgentsNeverTakeOverALiveClaim(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE board_member SET triage = 1 WHERE account_id = ?`, f.other.AccountID)
	tk, _ := f.held(f.robot, time.Hour)
	for _, p := range []auth.Principal{f.other, f.robot} {
		for _, confirm := range []bool{false, true} {
			_, err := f.takeover(p, tk, confirm)
			wantCode(t, err, contract.Forbidden)
		}
	}
	f.wantUntouched(tk, "robot")
}

func TestOnlyAnAgentsClaimInProgressIsTakenOver(t *testing.T) {
	f := newFixture(t)
	byHuman, _ := f.held(f.bob, 0)
	inReview, _ := f.held(f.robot, 0)
	f.move(f.robot, inReview, ticket.Review)
	for name, tk := range map[string]ticket.Ticket{
		"unclaimed":       f.create(ticket.Ready, "Free"),
		"held by a human": byHuman,
		"review hold":     inReview,
	} {
		_, err := f.takeover(f.alice, tk, true)
		if d := wantCode(t, err, contract.Conflict); d.Warning != "" || d.Reason == "" {
			t.Errorf("%s: details = %+v", name, d)
		}
	}
	for name, tk := range map[string]ticket.Ticket{"bob": byHuman, "robot": inReview} {
		if got := f.show(tk); got.Claim == nil || got.Claim.Holder != name {
			t.Errorf("claim = %+v, want it still with %s", got.Claim, name)
		}
	}
	if n := len(f.takeoverEvents()); n != 0 {
		t.Errorf("security events = %d, want 0", n)
	}
	_, err := f.takeover(f.principal("stranger", auth.KindHuman), byHuman, true)
	wantCode(t, err, contract.NotFound)
}

func TestClaimingAStaleTicketRecordsTheHandoff(t *testing.T) {
	for _, c := range []struct {
		name    string
		allowed string
		by      func(*fixture) auth.Principal
		want    contract.Code
	}{
		{"agent, allowed", "true", func(f *fixture) auth.Principal { return f.other }, contract.OK},
		{"agent, not allowed", "false", func(f *fixture) auth.Principal { return f.other }, contract.Forbidden},
		{"human, not allowed to agents", "false", func(f *fixture) auth.Principal { return f.alice }, contract.OK},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.setting("allow_agent_stale_takeover", c.allowed)
			f.setting("stale_timeout_ms", "2400000")
			tk := f.create(ticket.Ready, "Stale")
			f.wentStale(tk, f.robot, 5*time.Minute)
			got, err := f.claim(c.by(f), tk, Options{})
			wantCode(t, err, c.want)
			if c.want != contract.OK {
				if still := f.show(tk); !still.Attention || still.Claim != nil {
					t.Errorf("a refused claim changed the ticket: %+v", still)
				}
				return
			}
			if got.Ticket.Attention || got.Ticket.AttentionReason != "" {
				t.Error("the attention flag is still set")
			}
			f.wantTakenOverFrom(tk, f.robot.AccountID)
			message := f.lastAcquire(tk)
			if !strings.Contains(message, "Taken over from robot, inactive 45 min") {
				t.Errorf("history = %q", message)
			}
			if n := len(f.takeoverEvents()); n != 0 {
				t.Errorf("security events = %d; a stale claim is not a live takeover", n)
			}
		})
	}
}

func TestAnOrdinaryClaimIsNoHandoff(t *testing.T) {
	f := newFixture(t)
	f.setting("max_active_claims_per_agent", "2")
	flagged := f.create(ticket.Ready, "Flagged for another reason")
	f.mustClaim(f.robot, flagged, Options{})
	if _, err := f.release(f.robot, flagged, ""); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'look here' WHERE id = ?`, flagged.ID)
	cleared := f.create(ticket.Ready, "Flag cleared by a human")
	f.wentStale(cleared, f.robot, time.Minute)
	f.exec(`UPDATE ticket SET attention = 0, attention_reason = NULL WHERE id = ?`, cleared.ID)
	for _, tk := range []ticket.Ticket{flagged, cleared} {
		want := ""
		if tk.ID == flagged.ID {
			want = "Needed attention: look here"
		}
		if got := f.mustClaim(f.other, tk, Options{}); got.Note != want {
			t.Errorf("note = %q, want %q", got.Note, want)
		}
		f.wantTakenOverFrom(tk, 0)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE message LIKE '%Taken over%'`); n != 0 {
		t.Errorf("handoff entries = %d, want 0", n)
	}
}

func TestAStaleHandoffDoesNotNeedAStaleSession(t *testing.T) {
	for name, release := range map[string]func(*fixture, ticket.Ticket){
		"the agent process had ended": func(f *fixture, tk ticket.Ticket) {
			f.exec(`UPDATE agent_session SET ended_at = 1, end_reason = 'session_ended' WHERE ticket_id = ?`, tk.ID)
			f.staleRelease(tk, 5*time.Minute)
		},
		"sent back for changes and never picked up": func(f *fixture, tk ticket.Ticket) {
			f.exec(`UPDATE agent_session SET ended_at = 1, end_reason = 'review' WHERE ticket_id = ?`, tk.ID)
			f.exec(`UPDATE claim SET agent_session_id = NULL WHERE ticket_id = ?`, tk.ID)
			f.staleRelease(tk, 5*time.Minute)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tk := f.create(ticket.Ready, "Work")
			f.mustClaim(f.robot, tk, Options{})
			release(f, tk)
			if note := f.mustClaim(f.other, tk, Options{}).Note; !strings.HasPrefix(note, "Needed attention: ") || !strings.HasSuffix(note, ". Taken over from robot, inactive 35 min") {
				t.Errorf("note = %q", note)
			}
			f.wantTakenOverFrom(tk, f.robot.AccountID)
			if message := f.lastAcquire(tk); !strings.Contains(message, "Taken over from robot, inactive 35 min") {
				t.Errorf("history = %q", message)
			}
		})
	}
}

func (f *fixture) lastAcquire(tk ticket.Ticket) string {
	f.t.Helper()
	var message string
	f.scan(`SELECT message FROM activity WHERE action = 'claim.acquire' AND ticket_id = ? ORDER BY id DESC LIMIT 1`, []any{tk.ID}, &message)
	return message
}

func (f *fixture) flag(tk ticket.Ticket) {
	f.t.Helper()
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'author disabled' WHERE id = ?`, tk.ID)
}

func TestALaterClaimOrReleaseEndsTheHandoff(t *testing.T) {
	for name, handled := range map[string]func(*fixture, ticket.Ticket) error{
		"a human claimed and released it": func(f *fixture, tk ticket.Ticket) error {
			f.wentStale(tk, f.robot, time.Hour)
			f.mustClaim(f.alice, tk, Options{})
			_, err := f.release(f.alice, tk, "")
			return err
		},
		"released after the agent process ended": func(f *fixture, tk ticket.Ticket) error {
			c := f.mustClaim(f.robot, tk, Options{})
			f.exec(`UPDATE agent_session SET ended_at = ?, end_reason = 'session_ended' WHERE public_id = ?`, start.UnixMilli(), c.SessionID)
			_, err := f.release(f.robot, tk, "")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tk := f.create(ticket.Ready, "Work")
			if err := handled(f, tk); err != nil {
				t.Fatal(err)
			}
			f.flag(tk)
			f.mustClaim(f.other, tk, Options{})
			f.wantTakenOverFrom(tk, 0)
			message := f.lastAcquire(tk)
			if strings.Contains(message, "Taken over") {
				t.Errorf("history = %q", message)
			}
		})
	}
}

func (f *fixture) ticketCalls(p auth.Principal, tk ticket.Ticket) map[string]error {
	f.t.Helper()
	ctx, priority := context.Background(), "low"
	calls := map[string]error{}
	_, calls["release"] = f.release(p, tk, "")
	_, calls["move"] = f.tickets.Move(ctx, f.actor(p), tk.Ref, string(ticket.Review), nil)
	_, calls["edit"] = f.tickets.Edit(ctx, f.actor(p), tk.Ref, ticket.Patch{Priority: &priority}, 0)
	_, calls["close"] = f.tickets.Close(ctx, f.actor(p), tk.Ref, ticket.Closing{})
	_, calls["comment"] = f.tickets.AddComment(ctx, f.actor(p), tk.Ref, ticket.CommentText{Body: "Still here"})
	_, calls["claim"] = f.claim(p, tk, Options{})
	return calls
}

func TestTheOldAgentIsToldItsClaimWasTakenOver(t *testing.T) {
	f := newFixture(t)
	tk, _ := f.held(f.robot, 0)
	f.must(f.takeover(f.alice, tk, true))
	for name, err := range f.ticketCalls(f.robot, tk) {
		if got := contract.CodeOf(err); got != contract.TakenOver {
			t.Errorf("%s by the old agent = %v (code %q), want taken_over", name, err, got)
			continue
		}
		if d := wantCode(t, err, contract.TakenOver); d.Holder != "alice" || d.EndReason != EndTakenOver || !d.Since.Equal(start) {
			t.Errorf("%s: details = %+v", name, d)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM comment WHERE ticket_id = ?`, tk.ID); n != 0 {
		t.Errorf("comments = %d, want 0", n)
	}
	want := map[string]contract.Code{"comment": contract.OK, "claim": contract.AlreadyClaimed}
	for name, err := range f.ticketCalls(f.other, tk) {
		code, ok := want[name]
		if !ok {
			code = contract.Forbidden
		}
		if got := contract.CodeOf(err); got != code {
			t.Errorf("%s by an agent that never held it = %v (code %q), want %q", name, err, got, code)
		}
	}
}

func TestTheTakenOverNoticeEndsWithTheNewHoldersClaim(t *testing.T) {
	f := newFixture(t)
	now := start
	f.svc.pipeline = write.New(f.st, func() time.Time { return now })
	tk, _ := f.held(f.robot, 0)
	f.must(f.takeover(f.alice, tk, true))
	f.must(f.release(f.alice, tk, ""))
	comment := func(want contract.Code) {
		t.Helper()
		_, err := f.tickets.AddComment(context.Background(), f.actor(f.robot), tk.Ref, ticket.CommentText{Body: "Hello"})
		wantCode(t, err, want)
	}
	comment(contract.OK)
	now = now.Add(time.Minute)
	f.mustClaim(f.other, tk, Options{})
	comment(contract.OK)
	_, err := f.release(f.robot, tk, "")
	wantCode(t, err, contract.Forbidden)
	f.must(f.release(f.other, tk, ""))
	now = now.Add(time.Minute)
	f.mustClaim(f.robot, tk, Options{})
	comment(contract.OK)
	f.must(f.release(f.robot, tk, ""))
}

func TestClaimNextRecordsTheStaleHandoff(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Stale")
	f.wentStale(tk, f.robot, 5*time.Minute)
	if got := f.mustClaimNext(f.other, NextFilter{}, Options{}).Ticket; got.Ref != tk.Ref || got.Attention {
		t.Errorf("claimed %s with attention %v, want %s with the flag cleared", got.Ref, got.Attention, tk.Ref)
	}
	f.wantTakenOverFrom(tk, f.robot.AccountID)
	if message := f.lastAcquire(tk); !strings.Contains(message, "Taken over from robot, inactive 35 min") {
		t.Errorf("history = %q", message)
	}
}

func TestResumingReturnedWorkIsNoHandoff(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Sent back")
	f.mustClaim(f.robot, tk, Options{})
	f.returned(tk, f.robot)
	f.flag(tk)
	if got := f.mustClaimNext(f.robot, NextFilter{}, Options{}); got.Ticket.Ref != tk.Ref || got.SessionID == "" {
		t.Errorf("claim-next = %s with session %q, want %s resumed", got.Ticket.Ref, got.SessionID, tk.Ref)
	}
	f.wantTakenOverFrom(tk, 0)
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE message LIKE '%Taken over%'`); n != 0 {
		t.Errorf("handoff entries = %d, want 0", n)
	}
}

func TestATakeoverWithoutALiveSessionStillTellsTheOldAgent(t *testing.T) {
	for name, prepare := range map[string]func(*fixture, ticket.Ticket){
		"returned work not picked up": func(f *fixture, tk ticket.Ticket) { f.returned(tk, f.robot) },
		"the agent process had ended": func(f *fixture, tk ticket.Ticket) {
			f.exec(`UPDATE agent_session SET ended_at = 1, end_reason = 'session_ended' WHERE ticket_id = ?`, tk.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tk, _ := f.held(f.robot, 0)
			prepare(f, tk)
			f.must(f.takeover(f.alice, tk, true))
			_, err := f.release(f.robot, tk, "")
			wantCode(t, err, contract.TakenOver)
		})
	}
}

func TestTheOldHolderOfAStaleClaimIsNotToldOfATakeover(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Stale")
	f.wentStale(tk, f.robot, time.Minute)
	f.mustClaim(f.other, tk, Options{})
	_, err := f.release(f.robot, tk, "")
	wantCode(t, err, contract.Forbidden)
}
