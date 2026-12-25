package claim

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t       testing.TB
	st      *store.Store
	tickets *ticket.Service
	svc     *Service
	itime   int64
	board   int64
	alice   auth.Principal
	bob     auth.Principal
	robot   auth.Principal
	other   auth.Principal
}

func newFixture(t testing.TB) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, itime: 5000}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, epoch, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 3, 1, 1)`)
	f.alice = f.principal("alice", auth.KindHuman)
	f.bob = f.principal("bob", auth.KindHuman)
	f.robot = f.principal("robot", auth.KindAgent)
	f.other = f.principal("other", auth.KindAgent)
	f.board = f.addBoard("GJ", f.alice, f.bob, f.robot, f.other)
	pipeline := write.New(st, func() time.Time { return start })
	itime := func() int64 { return f.itime }
	f.tickets = ticket.New(st, pipeline, itime)
	f.svc = New(st, pipeline, f.tickets, itime)
	return f
}

func (f *fixture) exec(query string, args ...any) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(query, args...)
	if err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) scan(query string, args []any, out ...any) {
	f.t.Helper()
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(out...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	f.scan(query, args, &n)
	return n
}

func (f *fixture) principal(name string, kind auth.Kind) auth.Principal {
	f.t.Helper()
	id := f.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, 1)`, name, name, string(kind))
	return auth.Principal{AccountID: id, Kind: kind, Name: name, Scope: auth.ScopeFull}
}

func (f *fixture) addBoard(key string, members ...auth.Principal) int64 {
	f.t.Helper()
	id := f.exec(`INSERT INTO board (key, name, default_branch, created_at, updated_at) VALUES (?, ?, 'main', 1, 1)`, key, key)
	for _, m := range members {
		f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?, ?, 1)`, id, m.AccountID)
	}
	return id
}

func (f *fixture) setting(key, value string) {
	f.t.Helper()
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, ?, ?, 1)`, f.board, key, value)
}

func (f *fixture) actor(p auth.Principal) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}}
}

func (f *fixture) must(t ticket.Ticket, err error) ticket.Ticket {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *fixture) create(column ticket.Column, title string) ticket.Ticket {
	f.t.Helper()
	tk := f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "GJ", ticket.Fields{Title: title, Column: string(ticket.Ready)}))
	if column == ticket.Ready {
		return tk
	}
	return f.move(f.alice, tk, column)
}

func (f *fixture) move(p auth.Principal, tk ticket.Ticket, to ticket.Column) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Move(context.Background(), f.actor(p), tk.Ref, string(to), nil))
}

func (f *fixture) show(tk ticket.Ticket) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Show(context.Background(), f.alice.AccountID, tk.Ref))
}

func (f *fixture) claim(p auth.Principal, tk ticket.Ticket, opts Options) (Claimed, error) {
	return f.svc.Claim(context.Background(), f.actor(p), tk.Ref, opts)
}

func (f *fixture) mustClaim(p auth.Principal, tk ticket.Ticket, opts Options) Claimed {
	f.t.Helper()
	c, err := f.claim(p, tk, opts)
	if err != nil {
		f.t.Fatalf("Claim(%s) by %s: %v", tk.Ref, p.Name, err)
	}
	return c
}

func (f *fixture) release(p auth.Principal, tk ticket.Ticket, to string) (ticket.Ticket, error) {
	return f.svc.Release(context.Background(), f.actor(p), tk.Ref, to)
}

func (f *fixture) reviewed(tk ticket.Ticket, author, reviewer auth.Principal) (session string) {
	f.t.Helper()
	session = "review-" + tk.Ref
	id := f.exec(`INSERT INTO agent_session (public_id, account_id, ticket_id, kind, started_at) VALUES (?, ?, ?, 'review', 1)`, session, reviewer.AccountID, tk.ID)
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (?, ?, ?, 'review_hold', 3, 5)`, tk.ID, f.board, author.AccountID)
	f.exec(`INSERT INTO review_claim (ticket_id, board_id, account_id, agent_session_id, epoch, claimed_at, last_seen_itime) VALUES (?, ?, ?, ?, 3, 6, 6)`, tk.ID, f.board, reviewer.AccountID, id)
	return session
}

func (f *fixture) wantEnded(session, reason string) {
	f.t.Helper()
	var endedAt sql.NullInt64
	var got sql.NullString
	f.scan(`SELECT ended_at, end_reason FROM agent_session WHERE public_id = ?`, []any{session}, &endedAt, &got)
	if got.String != reason || endedAt.Int64 != start.UnixMilli() {
		f.t.Errorf("session ended at %v because %q, want %q", endedAt, got.String, reason)
	}
}

func (f *fixture) wantNoHolds(tk ticket.Ticket) {
	f.t.Helper()
	n := f.count(`SELECT (SELECT COUNT(*) FROM claim WHERE ticket_id = ?1) + (SELECT COUNT(*) FROM review_claim WHERE ticket_id = ?1)`, tk.ID)
	if n != 0 {
		f.t.Errorf("%s still has %d claims or holds", tk.Ref, n)
	}
}

func (f *fixture) lastEvent(entity string, tk ticket.Ticket) map[string]any {
	f.t.Helper()
	var change string
	f.scan(`SELECT change FROM board_event WHERE entity = ? AND entity_id = ? ORDER BY seq DESC LIMIT 1`, []any{entity, tk.ID}, &change)
	var out map[string]any
	if err := json.Unmarshal([]byte(change), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func wantCode(t testing.TB, err error, code contract.Code) errs.Details {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error = %v (code %q), want %q", err, got, code)
	}
	d, _ := errs.DetailsOf(err)
	return d
}

func TestAnAgentClaimsAReadyTicket(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('heartbeat_interval_ms', '60000', 1)`)
	tk := f.create(ticket.Ready, "Work")
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'went stale' WHERE id = ?`, tk.ID)
	started := start.Add(-time.Hour)
	c := f.mustClaim(f.robot, tk, Options{Branch: " feat/work ", ProcessID: 42, ProcessStartedAt: started})

	got := c.Ticket
	if got.Column != ticket.InProgress || got.Revision != tk.Revision+1 || got.Branch != "feat/work" || got.BaseBranch != "main" || got.Attention || got.AttentionReason != "" || got.UpdatedBy != "robot" {
		t.Errorf("ticket = %+v", got)
	}
	if got.Claim == nil || got.Claim.Kind != KindClaim || got.Claim.Holder != "robot" || !got.Claim.ClaimedAt.Equal(start) {
		t.Errorf("claim = %+v", got.Claim)
	}
	if c.SessionID == "" || c.HeartbeatInterval != time.Minute || len(c.Warnings) != 0 {
		t.Errorf("session %q, interval %v, warnings %v", c.SessionID, c.HeartbeatInterval, c.Warnings)
	}
	var epoch, seenItime, seenAt, account, pid, startedAt int64
	var kind string
	f.scan(`SELECT c.epoch, c.last_seen_itime, c.last_seen_at, s.account_id, s.kind, s.process_id, s.process_started_at
		FROM claim c JOIN agent_session s ON s.id = c.agent_session_id WHERE s.public_id = ? AND s.ended_at IS NULL`,
		[]any{c.SessionID}, &epoch, &seenItime, &seenAt, &account, &kind, &pid, &startedAt)
	if epoch != 3 || seenItime != 5000 || seenAt != start.UnixMilli() || account != f.robot.AccountID || kind != "claim" || pid != 42 || startedAt != started.UnixMilli() {
		t.Errorf("epoch %d, seen %d/%d, account %d, kind %q, process %d/%d", epoch, seenItime, seenAt, account, kind, pid, startedAt)
	}
	var message string
	f.scan(`SELECT message FROM activity WHERE action = 'claim.acquire' AND ticket_id = ? AND actor_id = ?`, []any{tk.ID, f.robot.AccountID}, &message)
	if !strings.Contains(message, "went stale") {
		t.Errorf("message = %q, want the cleared attention reason", message)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'ticket.edit' AND field = 'branch' AND ticket_id = ?`, tk.ID); n != 1 {
		t.Errorf("branch entries = %d, want 1", n)
	}
	event := f.lastEvent("ticket", tk)
	if event["column"] != "in_progress" || event["branch"] != "feat/work" || event["attention"] != false || event["revision"] != float64(got.Revision) {
		t.Errorf("ticket event = %v", event)
	}
	event = f.lastEvent("claim", tk)
	if holder, _ := event["claim"].(map[string]any); holder["holder"] != "robot" || event["ticket_id"] != float64(tk.ID) {
		t.Errorf("claim event = %v", event)
	}
}

func TestAHumanClaimHasNoSessionAndNoHeartbeat(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.alice, tk, Options{})
	if c.SessionID != "" || c.HeartbeatInterval != 0 {
		t.Errorf("session %q, interval %v", c.SessionID, c.HeartbeatInterval)
	}
	if n := f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND agent_session_id IS NULL AND last_seen_itime IS NULL AND last_seen_at IS NULL`, tk.ID); n != 1 {
		t.Errorf("claims without a heartbeat = %d, want 1", n)
	}
	f.move(f.alice, tk, ticket.InProgress)
	if n := f.count(`SELECT COUNT(*) FROM claim WHERE last_seen_itime IS NOT NULL`); n != 0 {
		t.Error("a write by a human holder started a stale timeout")
	}
}

func TestConcurrentClaimsHaveExactlyOneWinner(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	claimants := []auth.Principal{f.robot, f.other, f.alice, f.bob, f.robot, f.other, f.alice, f.bob}
	results := make([]error, len(claimants))
	var ready, done sync.WaitGroup
	ready.Add(1)
	for i, p := range claimants {
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Wait()
			_, results[i] = f.claim(p, tk, Options{})
		}()
	}
	ready.Done()
	done.Wait()
	holder := f.show(tk).Claim.Holder
	won := 0
	for i, err := range results {
		if err == nil {
			won++
			if claimants[i].Name != holder {
				t.Errorf("%s won, but %s holds the ticket", claimants[i].Name, holder)
			}
			continue
		}
		if d := wantCode(t, err, contract.AlreadyClaimed); d.Holder != holder || !d.Since.Equal(start) {
			t.Errorf("details = %+v, want holder %s since %v", d, holder, start)
		}
	}
	if won != 1 {
		t.Errorf("winners = %d, want 1", won)
	}
}

func TestWhichColumnsCanBeClaimed(t *testing.T) {
	for _, c := range []struct {
		column       ticket.Column
		agent, human contract.Code
	}{
		{ticket.Backlog, contract.Conflict, contract.OK},
		{ticket.Ready, contract.OK, contract.OK},
		{ticket.Review, contract.Conflict, contract.OK},
		{ticket.Done, contract.Conflict, contract.Conflict},
	} {
		t.Run(string(c.column), func(t *testing.T) {
			f := newFixture(t)
			_, err := f.claim(f.robot, f.create(c.column, "For the agent"), Options{})
			wantCode(t, err, c.agent)
			_, err = f.claim(f.alice, f.create(c.column, "For the human"), Options{})
			wantCode(t, err, c.human)
		})
	}
}

func TestAClosedTicketCannotBeClaimed(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.must(f.tickets.Close(context.Background(), f.actor(f.alice), tk.Ref, ticket.Closing{}))
	_, err := f.claim(f.alice, tk, Options{})
	wantCode(t, err, contract.Conflict)
}

func TestABlockedTicketNamesItsUnfinishedBlockers(t *testing.T) {
	f := newFixture(t)
	tk, first, second := f.create(ticket.Ready, "Work"), f.create(ticket.Ready, "First"), f.create(ticket.Ready, "Second")
	for _, b := range []ticket.Ticket{first, second} {
		f.must(f.tickets.AddDependency(context.Background(), f.actor(f.alice), tk.Ref, b.Ref))
	}
	f.move(f.alice, first, ticket.Done)
	for _, p := range []auth.Principal{f.robot, f.alice} {
		_, err := f.claim(p, tk, Options{})
		if d := wantCode(t, err, contract.Blocked); !slices.Equal(d.Blockers, []int64{second.Number}) || !strings.Contains(d.Reason, second.Ref) {
			t.Errorf("%s: details = %+v", p.Name, d)
		}
	}
	f.move(f.alice, second, ticket.Done)
	f.mustClaim(f.robot, tk, Options{})
}

func TestTheAgentClaimLimit(t *testing.T) {
	f := newFixture(t)
	f.setting("max_active_claims_per_agent", "2")
	elsewhere := f.addBoard("XY", f.alice, f.robot)
	away := f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "XY", ticket.Fields{Title: "Away", Column: "ready"}))
	if away.BoardID != elsewhere {
		t.Fatalf("board = %d", away.BoardID)
	}
	f.mustClaim(f.robot, away, Options{})
	held := f.create(ticket.Review, "Held for review")
	f.reviewed(held, f.robot, f.other)
	first := f.create(ticket.Ready, "First")
	f.mustClaim(f.robot, first, Options{})
	reviewing := f.create(ticket.Review, "Reviewing")
	f.reviewed(reviewing, f.other, f.robot)

	last := f.create(ticket.Ready, "One too many")
	_, err := f.claim(f.robot, last, Options{})
	wantCode(t, err, contract.ClaimLimit)
	if got := f.show(last); got.Column != ticket.Ready || got.Claim != nil {
		t.Errorf("a refused claim changed the ticket: %+v", got)
	}
	if _, err := f.release(f.robot, first, ""); err != nil {
		t.Fatal(err)
	}
	f.mustClaim(f.robot, last, Options{})
	for _, title := range []string{"One", "Two", "Three"} {
		f.mustClaim(f.alice, f.create(ticket.Ready, title), Options{})
	}
}

func TestAttentionTicketsFollowTheStaleTakeoverSetting(t *testing.T) {
	f := newFixture(t)
	f.setting("allow_agent_stale_takeover", "false")
	tk := f.create(ticket.Ready, "Stale")
	f.exec(`UPDATE ticket SET attention = 1 WHERE id = ?`, tk.ID)
	_, err := f.claim(f.robot, tk, Options{})
	wantCode(t, err, contract.Forbidden)
	if got := f.mustClaim(f.alice, tk, Options{}).Ticket; got.Attention {
		t.Error("the attention flag is still set")
	}
}

func TestBranchRecordingAndMismatch(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.robot, tk, Options{Branch: "feat/one"})
	if _, err := f.release(f.robot, tk, ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		branch   string
		warnings []string
	}{
		{"feat/two", []string{WarningBranchMismatch}},
		{"feat/one", []string{}},
		{"", []string{}},
	} {
		got := f.mustClaim(f.robot, tk, Options{Branch: c.branch})
		if got.Ticket.Branch != "feat/one" || !slices.Equal(got.Warnings, c.warnings) {
			t.Errorf("claim from %q: branch %q, warnings %v, want %v", c.branch, got.Ticket.Branch, got.Warnings, c.warnings)
		}
		if _, err := f.release(f.robot, tk, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvalidClaimOptions(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	for _, c := range []struct {
		field string
		opts  Options
	}{
		{ticket.FieldBranch, Options{Branch: "no spaces allowed"}},
		{FieldProcessID, Options{ProcessID: -1, ProcessStartedAt: start}},
		{FieldProcessStartedAt, Options{ProcessID: 7}},
		{FieldProcessStartedAt, Options{ProcessStartedAt: start}},
	} {
		_, err := f.claim(f.robot, tk, c.opts)
		if d := wantCode(t, err, contract.InvalidInput); d.Field != c.field {
			t.Errorf("%+v: field %q, want %q", c.opts, d.Field, c.field)
		}
	}
}

func TestOutsidersAndUnknownCallers(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	stranger := f.principal("stranger", auth.KindAgent)
	_, err := f.claim(stranger, tk, Options{})
	wantCode(t, err, contract.NotFound)
	_, err = f.release(stranger, tk, "")
	wantCode(t, err, contract.NotFound)
	_, err = f.claim(auth.Principal{}, tk, Options{})
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestARetriedClaimReturnsTheSameSession(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	a := f.actor(f.robot)
	a.Meta.RequestKey, a.Meta.RequestHash = "key", write.RequestHash("POST", "/claim", nil)
	first, err := f.svc.Claim(context.Background(), a, tk.Ref, Options{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Claim(context.Background(), a, tk.Ref, Options{})
	if err != nil || again.SessionID != first.SessionID {
		t.Errorf("retry = %q, %v, want session %q", again.SessionID, err, first.SessionID)
	}
}

func TestReleaseReturnsTheTicketToReadyAndKeepsItsApproval(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.robot, tk, Options{})
	got, err := f.release(f.robot, tk, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Column != ticket.Ready || got.Claim != nil || got.Attention || got.ApprovedBy != "alice" {
		t.Errorf("released = %+v", got)
	}
	f.wantNoHolds(tk)
	f.wantEnded(c.SessionID, EndReleased)
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'claim.release' AND ticket_id = ?`, tk.ID); n != 1 {
		t.Errorf("claim.release entries = %d, want 1", n)
	}
	event := f.lastEvent("claim", tk)
	if holder, ok := event["claim"]; !ok || holder != nil {
		t.Errorf("claim event = %v, want the claim gone", event)
	}
	f.mustClaim(f.other, tk, Options{})
}

func TestReleaseToAnotherColumn(t *testing.T) {
	f := newFixture(t)
	for to, reason := range map[string]string{"backlog": EndReleased, "done": EndDone} {
		tk := f.create(ticket.Ready, "Work")
		c := f.mustClaim(f.robot, tk, Options{})
		got, err := f.release(f.robot, tk, to)
		if err != nil || string(got.Column) != to || got.DoneAt.IsZero() != (to != "done") {
			t.Fatalf("release to %s = %+v, %v", to, got, err)
		}
		f.wantEnded(c.SessionID, reason)
	}
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.robot, tk, Options{})
	for _, to := range []string{"review", "in_progress", "nowhere"} {
		_, err := f.release(f.robot, tk, to)
		wantCode(t, err, contract.InvalidInput)
	}
}

func TestReleaseNeverApprovesForAnAgent(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.robot, tk, Options{})
	f.exec(`UPDATE ticket SET approved_at = NULL, approved_by = NULL WHERE id = ?`, tk.ID)
	_, err := f.release(f.robot, tk, "ready")
	wantCode(t, err, contract.Forbidden)
	got, err := f.release(f.bob, tk, "ready")
	if err != nil || got.ApprovedBy != "bob" {
		t.Errorf("released by a human: approved by %q, %v", got.ApprovedBy, err)
	}
}

func (f *fixture) edit(p auth.Principal, tk ticket.Ticket, patch ticket.Patch) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Edit(context.Background(), f.actor(p), tk.Ref, patch, f.show(tk).Revision))
}

func TestAnUnapprovedEditDropsTheApproval(t *testing.T) {
	text, agent, model := "Rewritten", "claude", "claude-opus-5-5"
	none := ""
	for name, patch := range map[string]ticket.Patch{
		"title":       {Title: &text},
		"description": {Description: &text},
		"ai agent":    {AIAgent: &none},
		"ai model":    {AIModel: &none},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (1, 'claude', 'Claude', 'custom', 1)`)
			f.exec(`INSERT INTO ai_model (id, product_id, model_key, display_name, source, updated_at) VALUES (1, 1, 'claude-opus-5-5', 'Opus', 'custom', 1)`)
			tk := f.create(ticket.Ready, "Work")
			f.edit(f.alice, tk, ticket.Patch{AIAgent: &agent, AIModel: &model})
			c := f.mustClaim(f.robot, tk, Options{})
			edited := f.edit(f.robot, tk, patch)
			if edited.Column != ticket.InProgress || edited.ApprovedBy != "" || !edited.ApprovedAt.IsZero() {
				t.Fatalf("after the edit: %s, approved by %q at %v", edited.Column, edited.ApprovedBy, edited.ApprovedAt)
			}
			var old, message string
			f.scan(`SELECT old_value, message FROM activity WHERE field = 'approved_by' AND ticket_id = ? AND new_value IS NULL`, []any{tk.ID}, &old, &message)
			if old != `"alice"` || !strings.Contains(message, name) {
				t.Errorf("history = %s, %q", old, message)
			}
			event := f.lastEvent("ticket", tk)
			for _, field := range []string{"approved_by", "approved_at"} {
				if v, ok := event[field]; !ok || v != nil {
					t.Errorf("event %s = %v (sent %v), want null", field, v, ok)
				}
			}
			for _, to := range []string{"", "ready"} {
				_, err := f.release(f.robot, tk, to)
				if d := wantCode(t, err, contract.Forbidden); !strings.Contains(d.Reason, "changed since it was approved") || !strings.Contains(d.Reason, "backlog") {
					t.Errorf("reason = %q", d.Reason)
				}
			}
			if got := f.show(tk); got.Column != ticket.InProgress || got.Claim == nil {
				t.Errorf("a refused release changed the ticket: %s, claim %+v", got.Column, got.Claim)
			}
			got, err := f.release(f.robot, tk, "backlog")
			if err != nil || got.Column != ticket.Backlog || got.ApprovedBy != "" {
				t.Fatalf("release to backlog = %s, approved by %q, %v", got.Column, got.ApprovedBy, err)
			}
			f.wantEnded(c.SessionID, EndReleased)
			_, err = f.claim(f.other, tk, Options{})
			wantCode(t, err, contract.Conflict)
		})
	}
}

func TestAnEditedTicketCanStillBeReleasedToDoneOrByAHuman(t *testing.T) {
	f := newFixture(t)
	title := "Rewritten"
	for to, p := range map[string]auth.Principal{"done": f.robot, "ready": f.bob} {
		tk := f.create(ticket.Ready, "Work")
		f.mustClaim(f.robot, tk, Options{})
		f.edit(f.robot, tk, ticket.Patch{Title: &title})
		got, err := f.release(p, tk, to)
		if err != nil || string(got.Column) != to {
			t.Fatalf("release to %s by %s = %s, %v", to, p.Name, got.Column, err)
		}
		if to == "ready" && got.ApprovedBy != "bob" {
			t.Errorf("approved by %q, want bob", got.ApprovedBy)
		}
	}
}

func TestAnEditInReviewDropsTheApprovalToo(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.robot, tk, Options{})
	f.move(f.robot, tk, ticket.Review)
	title := "Rewritten"
	if got := f.edit(f.robot, tk, ticket.Patch{Title: &title}); got.Column != ticket.Review || got.ApprovedBy != "" {
		t.Errorf("after the edit: %s, approved by %q", got.Column, got.ApprovedBy)
	}
}

func TestEditsThatKeepTheApproval(t *testing.T) {
	title, same, priority, branch := "Rewritten", "Work", "low", "feat/x"
	for _, c := range []struct {
		name     string
		by       func(*fixture) auth.Principal
		patch    ticket.Patch
		mayAgent bool
	}{
		{"nothing changed", func(f *fixture) auth.Principal { return f.robot }, ticket.Patch{Title: &same}, false},
		{"other fields", func(f *fixture) auth.Principal { return f.robot }, ticket.Patch{Priority: &priority, Branch: &branch}, false},
		{"title by a human", func(f *fixture) auth.Principal { return f.bob }, ticket.Patch{Title: &title}, false},
		{"title by an agent that may approve", func(f *fixture) auth.Principal { return f.robot }, ticket.Patch{Title: &title}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.mayAgent {
				f.setting("policy_agents_approve_ready", "true")
			}
			tk := f.create(ticket.Ready, "Work")
			f.mustClaim(f.robot, tk, Options{})
			if got := f.edit(c.by(f), tk, c.patch); got.ApprovedBy != "alice" {
				t.Fatalf("approved by %q after the edit, want alice", got.ApprovedBy)
			}
			want := "alice"
			if c.mayAgent {
				want = "robot"
			}
			got, err := f.release(f.robot, tk, "ready")
			if err != nil || got.Column != ticket.Ready || got.ApprovedBy != want {
				t.Errorf("released to %s, approved by %q, %v, want %s", got.Column, got.ApprovedBy, err, want)
			}
		})
	}
}

func TestWhoMayRelease(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	_, err := f.release(f.robot, tk, "")
	wantCode(t, err, contract.Conflict)
	c := f.mustClaim(f.robot, tk, Options{})
	_, err = f.release(f.other, tk, "")
	if d := wantCode(t, err, contract.Forbidden); d.Holder != "robot" {
		t.Errorf("holder = %q", d.Holder)
	}
	if _, err := f.release(f.alice, tk, ""); err != nil {
		t.Fatal(err)
	}
	f.wantEnded(c.SessionID, EndReleased)
	held := f.create(ticket.Review, "In review")
	f.reviewed(held, f.robot, f.other)
	_, err = f.release(f.robot, held, "")
	wantCode(t, err, contract.Conflict)
}

func TestAClaimCannotBeReleasedFromReview(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.robot, tk, Options{})
	f.move(f.robot, tk, ticket.Review)
	for _, p := range []auth.Principal{f.robot, f.alice} {
		for _, to := range []string{"done", "ready", "backlog", ""} {
			_, err := f.release(p, tk, to)
			if got := contract.CodeOf(err); got != contract.Conflict {
				t.Errorf("%s releases to %q: %v (code %q), want conflict", p.Name, to, err, got)
			}
		}
	}
	if got := f.show(tk); got.Column != ticket.Review || got.Claim == nil || got.Claim.Holder != "robot" || got.Claim.Kind != KindReviewHold {
		t.Errorf("ticket in %s with claim %+v, want it untouched in review", got.Column, got.Claim)
	}
}

func TestMovesAndClosingEndTheClaim(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		name, reason string
		by           auth.Principal
		leave        func(ticket.Ticket)
	}{
		{"backlog", EndReleased, f.robot, nil},
		{"ready", EndReleased, f.alice, nil},
		{"done", EndDone, f.robot, nil},
		{"close", EndReleased, f.robot, func(tk ticket.Ticket) {
			f.must(f.tickets.Close(context.Background(), f.actor(f.robot), tk.Ref, ticket.Closing{}))
		}},
	} {
		tk := f.create(ticket.Ready, "Work")
		got := f.mustClaim(f.robot, tk, Options{})
		if c.leave != nil {
			c.leave(tk)
		} else {
			f.move(c.by, tk, ticket.Column(c.name))
		}
		f.wantNoHolds(tk)
		f.wantEnded(got.SessionID, c.reason)
	}
}

func TestLeavingReviewEndsTheHoldAndTheReviewClaim(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		name, reason string
		leave        func(ticket.Ticket)
	}{
		{"done", EndApproved, func(tk ticket.Ticket) { f.move(f.alice, tk, ticket.Done) }},
		{"ready", EndReleased, func(tk ticket.Ticket) { f.move(f.alice, tk, ticket.Ready) }},
		{"claimed by a human", EndTakenOver, func(tk ticket.Ticket) { f.mustClaim(f.alice, tk, Options{}) }},
		{"closed", EndReleased, func(tk ticket.Ticket) {
			f.must(f.tickets.Close(context.Background(), f.actor(f.alice), tk.Ref, ticket.Closing{}))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			tk := f.create(ticket.Review, "Reviewed")
			session := f.reviewed(tk, f.robot, f.other)
			c.leave(tk)
			f.wantEnded(session, c.reason)
			if n := f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND kind = 'review_hold'`, tk.ID); n != 0 {
				t.Error("the review hold is still there")
			}
			if n := f.count(`SELECT COUNT(*) FROM review_claim WHERE ticket_id = ?`, tk.ID); n != 0 {
				t.Error("the review claim is still there")
			}
		})
	}
}

func TestMovingToReviewTurnsTheClaimIntoAReviewHold(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	c := f.mustClaim(f.robot, tk, Options{})
	got := f.move(f.robot, tk, ticket.Review)
	if got.Claim == nil || got.Claim.Holder != "robot" || got.Claim.Kind != KindReviewHold || got.Author != "robot" {
		t.Errorf("claim = %+v, author %q", got.Claim, got.Author)
	}
	f.wantEnded(c.SessionID, EndReview)
	if n := f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND agent_session_id IS NULL AND last_seen_itime IS NULL AND last_seen_at IS NULL`, tk.ID); n != 1 {
		t.Error("the review hold still has a session or a heartbeat")
	}
}

func TestInProgressNeedsAClaim(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	_, err := f.tickets.Move(context.Background(), f.actor(f.alice), tk.Ref, "in_progress", nil)
	wantCode(t, err, contract.InvalidInput)
}

func TestWritesByTheHolderRefreshTheClaim(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.mustClaim(f.robot, tk, Options{})
	seen := func() int64 {
		return f.count(`SELECT last_seen_itime FROM claim WHERE ticket_id = ?`, tk.ID)
	}
	ctx := context.Background()
	text := "Progress"
	f.itime = 6000
	if _, err := f.tickets.AddComment(ctx, f.actor(f.alice), tk.Ref, ticket.CommentText{Body: text}); err != nil {
		t.Fatal(err)
	}
	if got := seen(); got != 5000 {
		t.Fatalf("last seen = %d after someone else's comment, want 5000", got)
	}
	for name, change := range map[string]func() error{
		"comment": func() error {
			_, err := f.tickets.AddComment(ctx, f.actor(f.robot), tk.Ref, ticket.CommentText{Body: text})
			return err
		},
		"edit": func() error {
			_, err := f.tickets.Edit(ctx, f.actor(f.robot), tk.Ref, ticket.Patch{Branch: &text}, 0)
			return err
		},
		"label": func() error {
			_, err := f.tickets.AddLabel(ctx, f.actor(f.robot), tk.Ref, ticket.LabelName{Name: "ui"})
			return err
		},
		"link": func() error {
			_, err := f.tickets.AddLink(ctx, f.actor(f.robot), tk.Ref, ticket.NewLink{Kind: ticket.LinkBranch, Value: "x"})
			return err
		},
		"subtask": func() error {
			_, err := f.tickets.AddSubtask(ctx, f.actor(f.robot), tk.Ref, ticket.SubtaskText{Text: text}, nil)
			return err
		},
		"dependency": func() error {
			_, err := f.tickets.AddDependency(ctx, f.actor(f.robot), tk.Ref, f.create(ticket.Backlog, "Blocker").Ref)
			return err
		},
		"reorder": func() error {
			_, err := f.tickets.Move(ctx, f.actor(f.robot), tk.Ref, "in_progress", &ticket.Position{Top: true})
			return err
		},
	} {
		f.itime += 1000
		if err := change(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := seen(); got != f.itime {
			t.Errorf("last seen after %s = %d, want %d", name, got, f.itime)
		}
	}
	latest := f.itime
	f.itime = 100
	f.move(f.robot, tk, ticket.InProgress)
	if got := seen(); got != latest {
		t.Errorf("last seen = %d, want %d: it never goes back", got, latest)
	}
}

func TestAReviewersWritesRefreshTheReviewClaim(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Review, "Reviewed")
	f.reviewed(tk, f.robot, f.other)
	for _, p := range []auth.Principal{f.robot, f.other} {
		if _, err := f.tickets.AddComment(context.Background(), f.actor(p), tk.Ref, ticket.CommentText{Body: "Looks good"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count(`SELECT last_seen_itime FROM review_claim WHERE ticket_id = ?`, tk.ID); n != 5000 {
		t.Errorf("review claim last seen = %d, want 5000", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM claim WHERE ticket_id = ? AND last_seen_itime IS NULL`, tk.ID); n != 1 {
		t.Error("the review hold got a heartbeat")
	}
}

func TestAFailedClaimKeepsNothing(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	down := errors.New("hook is down")
	f.tickets.OnLeave(func(*write.W, ticket.Leave) error { return down })
	if _, err := f.claim(f.robot, tk, Options{Branch: "feat/x"}); !errors.Is(err, down) {
		t.Fatalf("error = %v", err)
	}
	if got := f.show(tk); got.Column != ticket.Ready || got.Branch != "" || got.Claim != nil || got.Revision != tk.Revision {
		t.Errorf("ticket = %+v", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM agent_session`); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
}

func TestTheTicketListFollowsClaimsAndReleases(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.create(ticket.Ready, "Someone else's")
	held := func(column ticket.Column) []ticket.ListedTicket {
		t.Helper()
		filter := ticket.Filter{Columns: []string{string(column)}, Holder: "robot"}
		page, err := f.tickets.List(context.Background(), f.alice.AccountID, "GJ", filter, ticket.Page{})
		if err != nil {
			t.Fatal(err)
		}
		return page.Tickets
	}
	f.mustClaim(f.robot, tk, Options{})
	got := held(ticket.InProgress)
	if len(got) != 1 || got[0].Ref != tk.Ref || got[0].Holder == nil || *got[0].Holder != (ticket.Person{Name: "robot", Kind: "agent"}) {
		t.Errorf("held by robot = %+v, want %s", got, tk.Ref)
	}
	if _, err := f.release(f.robot, tk, ""); err != nil {
		t.Fatal(err)
	}
	if got := append(held(ticket.InProgress), held(ticket.Ready)...); len(got) != 0 {
		t.Errorf("held after the release = %+v, want none", got)
	}
}

func TestClaimsTellTheTicketsEpic(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, ?, 1, 'Login', 1, 1)`, f.board)
	tk := f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "GJ", ticket.Fields{Title: "Work", Column: "ready", Epic: "GJ-E1"}))
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"claim", func() error {
			_, err := f.svc.Claim(context.Background(), f.actor(f.robot), tk.Ref, Options{})
			return err
		}},
		{"release", func() error {
			_, err := f.svc.Release(context.Background(), f.actor(f.robot), tk.Ref, "")
			return err
		}},
	} {
		f.exec(`DELETE FROM board_event`)
		if err := step.run(); err != nil {
			t.Fatal(err)
		}
		if n := f.count(`SELECT COUNT(DISTINCT entity) FROM board_event WHERE entity IN ('ticket', 'claim') AND json_extract(change, '$.epic_id') = 8`); n != 2 {
			t.Errorf("%s: %d of the ticket and claim events name the epic, want both", step.name, n)
		}
		if n := f.count(`SELECT COUNT(*) FROM board_event WHERE json_extract(change, '$.epic_id') IS NULL`); n != 0 {
			t.Errorf("%s: %d events leave the epic out", step.name, n)
		}
	}
}
