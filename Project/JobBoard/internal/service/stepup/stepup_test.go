package stepup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t        *testing.T
	st       *store.Store
	svc      *Service
	pipeline *write.Pipeline
	mu       sync.Mutex
	now      time.Time
	alice    auth.Principal
	bob      auth.Principal
	agent    auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.alice = auth.Principal{AccountID: f.account("alice", "human"), Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	f.bob = auth.Principal{AccountID: f.account("bob", "human"), Kind: auth.KindHuman, Name: "bob", Scope: auth.ScopeFull}
	f.agent = auth.Principal{AccountID: f.account("robot", "agent"), Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	f.exec(`INSERT INTO api_token (id, account_id, token_hash, hint, created_at) VALUES (7, ?, x'01', 'abcd', 1)`, f.alice.AccountID)
	f.alice.TokenID = 7
	f.svc = New(st)
	f.svc.Now = f.clock
	f.svc.BaseURL = "http://127.0.0.1:7420/"
	f.pipeline = write.New(st, f.clock)
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) account(name, kind string) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, 1)`, name, name, kind)
	if err != nil {
		f.t.Fatalf("insert account: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) session(accountID int64) int64 {
	f.t.Helper()
	now := f.clock()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (?, randomblob(32), (SELECT epoch FROM instance), ?, ?, ?)`,
		accountID, now.UnixMilli(), now.Add(24*time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		f.t.Fatalf("insert web session: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) bumpEpoch() {
	f.exec(`UPDATE instance SET epoch = epoch + 1`)
}

func (f *fixture) request(p auth.Principal, action string, params any) string {
	f.t.Helper()
	id, _, err := f.svc.Request(context.Background(), p, action, params, "Clear out 412 closed tickets on board GJ")
	if err != nil {
		f.t.Fatalf("Request: %v", err)
	}
	return id
}

func (f *fixture) approved(action string, params any) string {
	f.t.Helper()
	id := f.request(f.alice, action, params)
	if err := f.svc.Approve(context.Background(), id, f.session(f.alice.AccountID)); err != nil {
		f.t.Fatalf("Approve: %v", err)
	}
	return id
}

func (f *fixture) consume(p auth.Principal, id, action string, params any) error {
	f.t.Helper()
	_, err := f.pipeline.Do(context.Background(), write.Meta{ActorID: p.AccountID, Interface: write.InterfaceAPI}, func(w *write.W) (write.Result, error) {
		return write.Result{}, f.svc.Consume(w, id, action, params)
	})
	return err
}

func (f *fixture) status(id string) (string, bool) {
	f.t.Helper()
	var status string
	var used bool
	err := f.st.Task.Reader.QueryRow(`SELECT status, used_at IS NOT NULL FROM step_up WHERE public_id = ?`, id).Scan(&status, &used)
	if err != nil {
		f.t.Fatalf("read step-up: %v", err)
	}
	return status, used
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error = %v (%s), want %s", err, got, code)
	}
}

var clearOut = map[string]any{"board": "GJ", "closed_before": "2026-06-01", "count": 412}

func TestRequestRecordsTheExactPendingAction(t *testing.T) {
	f := newFixture(t)
	f.bumpEpoch()
	id, link, err := f.svc.Request(context.Background(), f.alice, " clearout.run ", map[string]any{"z": 1, "a": map[string]any{"y": true, "b": "<x>"}}, "  Clear out 412 closed tickets  ")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if len(id) < 26 {
		t.Errorf("public id %q is too short to be unguessable", id)
	}
	if want := "http://127.0.0.1:7420/step-up/" + id; link != want {
		t.Errorf("url = %q, want %q", link, want)
	}
	var action, params, description, status string
	var by, token, epoch, created, expires int64
	err = f.st.Task.Reader.QueryRow(`SELECT action, params, description, status, requested_by, requested_via_token_id, epoch, created_at, expires_at FROM step_up WHERE public_id = ?`, id).
		Scan(&action, &params, &description, &status, &by, &token, &epoch, &created, &expires)
	if err != nil {
		t.Fatal(err)
	}
	if action != "clearout.run" || description != "Clear out 412 closed tickets" || status != "pending" {
		t.Errorf("action %q description %q status %q", action, description, status)
	}
	if want := `{"a":{"b":"<x>","y":true},"z":1}`; params != want {
		t.Errorf("params = %s, want canonical %s", params, want)
	}
	if by != f.alice.AccountID || token != 7 || epoch != 2 {
		t.Errorf("requested_by %d token %d epoch %d, want %d, 7, 2", by, token, epoch, f.alice.AccountID)
	}
	if created != start.UnixMilli() || expires != start.Add(5*time.Minute).UnixMilli() {
		t.Errorf("created %d expires %d, want expiry 5 minutes after %d", created, expires, start.UnixMilli())
	}
}

func TestAgentRequestIsRefused(t *testing.T) {
	f := newFixture(t)
	_, _, err := f.svc.Request(context.Background(), f.agent, "board.create", clearOut, "Create board GJ")
	wantCode(t, err, contract.Forbidden)
	err = f.svc.Demand(context.Background(), f.agent, "board.create", clearOut, "Create board GJ")
	wantCode(t, err, contract.Forbidden)
	var n int
	if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM step_up`).Scan(&n); err != nil || n != 0 {
		t.Errorf("step-ups stored = %d (%v), want 0", n, err)
	}
}

func TestRequestNeedsAnAccount(t *testing.T) {
	f := newFixture(t)
	_, _, err := f.svc.Request(context.Background(), auth.Principal{}, "board.create", nil, "Create board GJ")
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestRequestValidatesItsInput(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name        string
		action      string
		params      any
		description string
		code        contract.Code
	}{
		{"empty action", " ", nil, "x", contract.InvalidInput},
		{"long action", strings.Repeat("a", MaxActionBytes+1), nil, "x", contract.InvalidInput},
		{"empty description", "a.b", nil, "  ", contract.InvalidInput},
		{"long description", "a.b", nil, strings.Repeat("d", MaxDescriptionBytes+1), contract.InvalidInput},
		{"bad params", "a.b", json.RawMessage(`{`), "x", contract.InvalidInput},
		{"huge params", "a.b", strings.Repeat("p", MaxParamsBytes), "x", contract.TooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := f.svc.Request(context.Background(), f.alice, c.action, c.params, c.description)
			wantCode(t, err, c.code)
		})
	}
}

func TestDemandAnswersStepUpRequiredWithIDAndURL(t *testing.T) {
	f := newFixture(t)
	err := f.svc.Demand(context.Background(), f.alice, "clearout.run", clearOut, "Clear out")
	wantCode(t, err, contract.StepUpRequired)
	d, ok := errs.DetailsOf(err)
	if !ok || d.StepUpID == "" || d.URL != f.svc.URL(d.StepUpID) {
		t.Fatalf("details = %+v, want the step-up id and its url", d)
	}
	if status, _ := f.status(d.StepUpID); status != "pending" {
		t.Errorf("status = %s, want pending", status)
	}
}

func TestCanonicalSortsKeysAndKeepsNumbers(t *testing.T) {
	a, err := Canonical(json.RawMessage(`{ "b": 1.50, "a": [3, {"d": null, "c": "&"}] }`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":[3,{"c":"&","d":null}],"b":1.50}`; a != want {
		t.Errorf("canonical = %s, want %s", a, want)
	}
	b, _ := Canonical(map[string]any{"a": []any{3, map[string]any{"c": "&", "d": nil}}, "b": json.Number("1.50")})
	if a != b {
		t.Errorf("same parameters gave %s and %s", a, b)
	}
}

func TestApprovedStepUpIsConsumedOnce(t *testing.T) {
	f := newFixture(t)
	id := f.approved("clearout.run", clearOut)
	if err := f.consume(f.alice, id, "clearout.run", map[string]any{"count": 412, "closed_before": "2026-06-01", "board": "GJ"}); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if status, used := f.status(id); status != "used" || !used {
		t.Errorf("status %s used %v, want used", status, used)
	}
	err := f.consume(f.alice, id, "clearout.run", clearOut)
	wantCode(t, err, contract.StepUpRequired)
}

func TestConsumeRefusesWhatWasNotApproved(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(f *fixture) string
		as      func(f *fixture) auth.Principal
		action  string
		params  any
	}{
		{"no step-up", func(*fixture) string { return "" }, nil, "clearout.run", clearOut},
		{"unknown", func(*fixture) string { return "NOSUCHSTEPUP" }, nil, "clearout.run", clearOut},
		{"pending", func(f *fixture) string { return f.request(f.alice, "clearout.run", clearOut) }, nil, "clearout.run", clearOut},
		{"rejected", func(f *fixture) string {
			id := f.request(f.alice, "clearout.run", clearOut)
			if err := f.svc.Reject(context.Background(), id, f.session(f.alice.AccountID)); err != nil {
				f.t.Fatal(err)
			}
			return id
		}, nil, "clearout.run", clearOut},
		{"expired", func(f *fixture) string {
			id := f.approved("clearout.run", clearOut)
			f.advance(Lifetime)
			return id
		}, nil, "clearout.run", clearOut},
		{"old epoch", func(f *fixture) string {
			id := f.approved("clearout.run", clearOut)
			f.bumpEpoch()
			return id
		}, nil, "clearout.run", clearOut},
		{"other requester", func(f *fixture) string { return f.approved("clearout.run", clearOut) }, func(f *fixture) auth.Principal { return f.bob }, "clearout.run", clearOut},
		{"other action", func(f *fixture) string { return f.approved("clearout.run", clearOut) }, nil, "board.archive", clearOut},
		{"other params", func(f *fixture) string { return f.approved("clearout.run", clearOut) }, nil, "clearout.run", map[string]any{"board": "GJ", "closed_before": "2026-06-01", "count": 413}},
		{"extra param", func(f *fixture) string { return f.approved("clearout.run", clearOut) }, nil, "clearout.run", map[string]any{"board": "GJ", "closed_before": "2026-06-01", "count": 412, "all": true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			id := c.prepare(f)
			as := f.alice
			if c.as != nil {
				as = c.as(f)
			}
			wantCode(t, f.consume(as, id, c.action, c.params), contract.StepUpRequired)
			var used int
			if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM step_up WHERE used_at IS NOT NULL OR status = 'used'`).Scan(&used); err != nil || used != 0 {
				t.Errorf("used step-ups = %d (%v), want 0", used, err)
			}
		})
	}
}

func TestMismatchLeavesTheStepUpUsableForTheRightAction(t *testing.T) {
	f := newFixture(t)
	id := f.approved("clearout.run", clearOut)
	wantCode(t, f.consume(f.alice, id, "clearout.run", map[string]any{"board": "XX"}), contract.StepUpRequired)
	if err := f.consume(f.alice, id, "clearout.run", clearOut); err != nil {
		t.Fatalf("Consume after a mismatch: %v", err)
	}
}

func TestFailedActionDoesNotUseTheStepUp(t *testing.T) {
	f := newFixture(t)
	id := f.approved("clearout.run", clearOut)
	boom := errors.New("action failed")
	_, err := f.pipeline.Do(context.Background(), write.Meta{ActorID: f.alice.AccountID}, func(w *write.W) (write.Result, error) {
		if err := f.svc.Consume(w, id, "clearout.run", clearOut); err != nil {
			return write.Result{}, err
		}
		return write.Result{}, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v, want the action's error", err)
	}
	if status, used := f.status(id); status != "approved" || used {
		t.Errorf("status %s used %v after a rolled-back action, want approved and unused", status, used)
	}
	if err := f.consume(f.alice, id, "clearout.run", clearOut); err != nil {
		t.Errorf("Consume after the rollback: %v", err)
	}
}

func TestApproveChecksTheWebSession(t *testing.T) {
	cases := []struct {
		name    string
		session func(f *fixture) int64
		code    contract.Code
	}{
		{"unknown session", func(*fixture) int64 { return 999 }, contract.Forbidden},
		{"other user's session", func(f *fixture) int64 { return f.session(f.bob.AccountID) }, contract.Forbidden},
		{"old epoch session", func(f *fixture) int64 {
			id := f.session(f.alice.AccountID)
			f.exec(`UPDATE web_session SET epoch = epoch - 1 WHERE id = ?`, id)
			return id
		}, contract.Forbidden},
		{"no re-authentication", func(f *fixture) int64 {
			id := f.session(f.alice.AccountID)
			f.exec(`UPDATE web_session SET last_reauth_at = NULL WHERE id = ?`, id)
			return id
		}, contract.Forbidden},
		{"stale re-authentication", func(f *fixture) int64 {
			id := f.session(f.alice.AccountID)
			f.exec(`UPDATE web_session SET last_reauth_at = ? WHERE id = ?`, f.clock().Add(-ReauthWindow-time.Millisecond).UnixMilli(), id)
			return id
		}, contract.Forbidden},
		{"signed out", func(f *fixture) int64 {
			id := f.session(f.alice.AccountID)
			f.exec(`UPDATE web_session SET revoked_at = 1 WHERE id = ?`, id)
			return id
		}, contract.Forbidden},
		{"expired session", func(f *fixture) int64 {
			id := f.session(f.alice.AccountID)
			f.exec(`UPDATE web_session SET expires_at = ? WHERE id = ?`, f.clock().UnixMilli(), id)
			return id
		}, contract.Forbidden},
		{"disabled account", func(f *fixture) int64 {
			id := f.session(f.alice.AccountID)
			f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.alice.AccountID)
			return id
		}, contract.AccountDisabled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			id := f.request(f.alice, "clearout.run", clearOut)
			session := c.session(f)
			wantCode(t, f.svc.Approve(context.Background(), id, session), c.code)
			wantCode(t, f.svc.Reject(context.Background(), id, session), c.code)
			if status, _ := f.status(id); status != "pending" {
				t.Errorf("status = %s, want pending", status)
			}
		})
	}
}

func TestReauthenticationWithinFiveMinutesIsEnough(t *testing.T) {
	f := newFixture(t)
	id := f.request(f.alice, "clearout.run", clearOut)
	session := f.session(f.alice.AccountID)
	f.exec(`UPDATE web_session SET last_reauth_at = ? WHERE id = ?`, f.clock().Add(-ReauthWindow).UnixMilli(), session)
	if err := f.svc.Approve(context.Background(), id, session); err != nil {
		t.Fatalf("Approve with a re-authentication exactly five minutes old: %v", err)
	}
}

func TestApproveRefusesAStepUpThatIsNotPending(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(f *fixture) string
		code    contract.Code
	}{
		{"unknown", func(*fixture) string { return "NOSUCHSTEPUP" }, contract.NotFound},
		{"expired", func(f *fixture) string {
			id := f.request(f.alice, "clearout.run", clearOut)
			f.advance(Lifetime)
			return id
		}, contract.Conflict},
		{"old epoch", func(f *fixture) string {
			id := f.request(f.alice, "clearout.run", clearOut)
			f.bumpEpoch()
			return id
		}, contract.Conflict},
		{"already approved", func(f *fixture) string { return f.approved("clearout.run", clearOut) }, contract.Conflict},
		{"already used", func(f *fixture) string {
			id := f.approved("clearout.run", clearOut)
			if err := f.consume(f.alice, id, "clearout.run", clearOut); err != nil {
				f.t.Fatal(err)
			}
			return id
		}, contract.Conflict},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			id := c.prepare(f)
			wantCode(t, f.svc.Approve(context.Background(), id, f.session(f.alice.AccountID)), c.code)
		})
	}
}

func TestDecisionsAreInTheSecurityLog(t *testing.T) {
	f := newFixture(t)
	approved := f.request(f.alice, "clearout.run", clearOut)
	session := f.session(f.alice.AccountID)
	if err := f.svc.Approve(context.Background(), approved, session); err != nil {
		t.Fatal(err)
	}
	rejected := f.request(f.alice, "board.archive", map[string]any{"board": "GJ"})
	if err := f.svc.Reject(context.Background(), rejected, session); err != nil {
		t.Fatal(err)
	}
	var got []store.SecurityEvent
	if err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		got, err = sec.Events(context.Background())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("security events = %d, want 2", len(got))
	}
	for i, want := range []struct{ event, id, action string }{{EventApprove, approved, "clearout.run"}, {EventReject, rejected, "board.archive"}} {
		ev := got[i]
		var details struct {
			StepUpID string `json:"step_up_id"`
			Action   string `json:"action"`
		}
		_ = json.Unmarshal(ev.Details, &details)
		if ev.Event != want.event || ev.AccountID != f.alice.AccountID || ev.AccountName != "alice" || ev.SessionID != session || ev.TokenID != 7 || ev.Interface != "web" || details.StepUpID != want.id || details.Action != want.action {
			t.Errorf("event %d = %+v details %+v, want %s for %s", i, ev, details, want.event, want.id)
		}
	}
	if status, _ := f.status(rejected); status != "rejected" {
		t.Errorf("rejected step-up status = %s", status)
	}
}

func TestGetIsForTheRequesterOnly(t *testing.T) {
	f := newFixture(t)
	id := f.request(f.alice, "clearout.run", clearOut)
	got, err := f.svc.Get(context.Background(), f.alice.AccountID, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != id || got.Status != StatusPending || got.Action != "clearout.run" || string(got.Params) != `{"board":"GJ","closed_before":"2026-06-01","count":412}` || !got.ExpiresAt.Equal(start.Add(Lifetime)) || got.URL != f.svc.URL(id) {
		t.Errorf("Get = %+v", got)
	}
	_, err = f.svc.Get(context.Background(), f.bob.AccountID, id)
	wantCode(t, err, contract.NotFound)
	f.advance(Lifetime)
	if got, _ := f.svc.Get(context.Background(), f.alice.AccountID, id); got.Status != StatusExpired {
		t.Errorf("status after expiry = %s, want expired", got.Status)
	}
}

func TestWaitReturnsOnApproval(t *testing.T) {
	f := newFixture(t)
	id := f.request(f.alice, "clearout.run", clearOut)
	session := f.session(f.alice.AccountID)
	done := make(chan StepUp, 1)
	go func() {
		got, err := f.svc.Wait(context.Background(), f.alice.AccountID, id, MaxWait)
		if err != nil {
			t.Errorf("Wait: %v", err)
		}
		done <- got
	}()
	time.Sleep(50 * time.Millisecond)
	if err := f.svc.Approve(context.Background(), id, session); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.Status != StatusApproved || !got.DecidedAt.Equal(start) {
			t.Errorf("Wait = %+v, want approved", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after the approval")
	}
}

func TestWaitGivesUpAfterTheWaitWithThePendingStepUp(t *testing.T) {
	f := newFixture(t)
	id := f.request(f.alice, "clearout.run", clearOut)
	began := time.Now()
	got, err := f.svc.Wait(context.Background(), f.alice.AccountID, id, 30*time.Millisecond)
	if err != nil || got.Status != StatusPending {
		t.Fatalf("Wait = %+v, %v; want pending", got, err)
	}
	if time.Since(began) < 30*time.Millisecond {
		t.Error("Wait returned before the wait ended")
	}
}

func TestWaitReturnsAtOnceWhenDecidedOrExpired(t *testing.T) {
	f := newFixture(t)
	id := f.approved("clearout.run", clearOut)
	if got, err := f.svc.Wait(context.Background(), f.alice.AccountID, id, MaxWait); err != nil || got.Status != StatusApproved {
		t.Errorf("Wait on approved = %+v, %v", got, err)
	}
	f.advance(Lifetime)
	if got, err := f.svc.Wait(context.Background(), f.alice.AccountID, id, MaxWait); err != nil || got.Status != StatusExpired {
		t.Errorf("Wait on expired = %+v, %v", got, err)
	}
	_, err := f.svc.Wait(context.Background(), f.bob.AccountID, id, MaxWait)
	wantCode(t, err, contract.NotFound)
}

func TestWaitEndsWithTheRequest(t *testing.T) {
	f := newFixture(t)
	id := f.request(f.alice, "clearout.run", clearOut)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got, err := f.svc.Wait(ctx, f.alice.AccountID, id, MaxWait)
	if err != nil || got.Status != StatusPending {
		t.Errorf("Wait = %+v, %v; want pending", got, err)
	}
}
