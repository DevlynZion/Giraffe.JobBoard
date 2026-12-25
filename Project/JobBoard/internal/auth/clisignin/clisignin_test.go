package clisignin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const testIP = "127.0.0.1"

type fixture struct {
	t        *testing.T
	st       *store.Store
	svc      *Service
	tokens   *token.Service
	failures *auth.FailureCounter
	now      time.Time
	alice    auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC), failures: auth.NewFailureCounter()}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1)`)
	clock := func() time.Time { return f.now }
	f.tokens = token.NewService(st, nil)
	f.tokens.Now = clock
	f.tokens.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.svc = New(st, f.tokens)
	f.svc.Now = clock
	f.svc.Wait = 0
	f.svc.Failures = f.failures
	f.svc.BaseURL = "http://localhost:7744"
	f.alice = f.session(f.now)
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

func (f *fixture) session(reauthAt time.Time) auth.Principal {
	f.t.Helper()
	id := f.exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 1, ?, ?, ?)`,
		f.now.UnixMilli(), f.now.Add(time.Hour).UnixMilli(), reauthAt.UnixMilli())
	return auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", SessionID: id, Scope: auth.ScopeFull}
}

func (f *fixture) create() Created {
	f.t.Helper()
	created, err := f.svc.Create(context.Background(), "laptop, jobboard 1.2.3", testIP)
	if err != nil {
		f.t.Fatalf("Create: %v", err)
	}
	return created
}

func (f *fixture) approve(id string) {
	f.t.Helper()
	if _, err := f.svc.Approve(context.Background(), f.alice, id, testIP); err != nil {
		f.t.Fatalf("Approve: %v", err)
	}
}

func (f *fixture) collect(c Created) (Collected, error) {
	return f.svc.Collect(context.Background(), c.ID, c.PollSecret, testIP)
}

func (f *fixture) wantStatus(c Created, want Status) {
	f.t.Helper()
	got, err := f.collect(c)
	if err != nil || got.Status != want || got.Token != "" {
		f.t.Fatalf("Collect = %+v, %v, want status %q without a token", got, err, want)
	}
}

func (f *fixture) tokenCount() int {
	f.t.Helper()
	var n int
	if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM api_token`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) events() []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		out, err = sec.Events(context.Background())
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); err == nil || got != code {
		t.Fatalf("error %v has code %q, want %q", err, got, code)
	}
}

func TestCreateStoresOnlyTheSecretHash(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	if !regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`).MatchString(c.UserCode) {
		t.Errorf("user code = %q", c.UserCode)
	}
	if c.URL != "http://localhost:7744/cli-signin/"+c.ID || c.ExpiresIn != 10*time.Minute || c.PollSecret == "" {
		t.Errorf("created = %+v", c)
	}
	var stored []byte
	var status string
	var expires int64
	if err := f.st.Task.Reader.QueryRow(`SELECT poll_secret_hash, status, expires_at FROM cli_signin WHERE public_id = ?`, c.ID).Scan(&stored, &status, &expires); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, hash(c.PollSecret)) || bytes.Contains(stored, []byte(c.PollSecret)) {
		t.Error("the stored secret is not its SHA-256")
	}
	if status != "pending" || expires != f.now.Add(10*time.Minute).UnixMilli() {
		t.Errorf("status %q, expires_at %d", status, expires)
	}
}

func TestCreateChecksTheLabel(t *testing.T) {
	f := newFixture(t)
	for label, code := range map[string]contract.Code{
		"":                       contract.InvalidInput,
		"  ":                     contract.InvalidInput,
		"two\nlines":             contract.InvalidInput,
		"esc\x1b[31m":            contract.InvalidInput,
		"right-to-left \u202e":   contract.InvalidInput,
		strings.Repeat("é", 201): contract.TooLarge,
	} {
		_, err := f.svc.Create(context.Background(), label, testIP)
		wantCode(t, err, code)
	}
	if _, err := f.svc.Create(context.Background(), strings.Repeat("é", 200), testIP); err != nil {
		t.Errorf("200 characters: %v", err)
	}
}

type refusingLimiter struct{}

func (refusingLimiter) AllowSignIn(string) error { return errs.ErrRateLimited }

func (refusingLimiter) CheckSource(string) error { return errs.ErrRateLimited }

func TestCreateIsRateLimited(t *testing.T) {
	f := newFixture(t)
	f.svc.Limiter = refusingLimiter{}
	_, err := f.svc.Create(context.Background(), "laptop", testIP)
	wantCode(t, err, contract.RateLimited)
}

func TestApprovedSignInGivesAWorkingToken(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	f.wantStatus(c, StatusPending)
	shown, err := f.svc.Get(context.Background(), f.alice, c.ID)
	if err != nil || shown.UserCode != c.UserCode || shown.ClientLabel != "laptop, jobboard 1.2.3" || shown.Status != StatusPending {
		t.Fatalf("Get = %+v, %v", shown, err)
	}
	f.approve(c.ID)
	got, err := f.collect(c)
	if err != nil || got.Status != StatusCollected || got.Account != "alice" {
		t.Fatalf("Collect = %+v, %v", got, err)
	}
	p, err := f.tokens.Authenticate(context.Background(), token.Presented{Token: got.Token, Source: token.SourceStore, SourceIP: testIP})
	if err != nil || p.AccountID != 1 || p.Kind != auth.KindHuman || !p.CanAdminister() {
		t.Fatalf("Authenticate = %+v, %v", p, err)
	}
	var label, status string
	var tokenID, approvedBy, sessionID int64
	if err := f.st.Task.Reader.QueryRow(`SELECT t.label, c.status, c.token_id, c.approved_by, c.approved_session_id FROM cli_signin AS c JOIN api_token AS t ON t.id = c.token_id`).Scan(&label, &status, &tokenID, &approvedBy, &sessionID); err != nil {
		t.Fatal(err)
	}
	if label != "laptop, jobboard 1.2.3" || status != "collected" || tokenID != p.TokenID || approvedBy != 1 || sessionID != f.alice.SessionID {
		t.Errorf("label %q status %q token %d approver %d session %d", label, status, tokenID, approvedBy, sessionID)
	}

	events := f.events()
	if len(events) != 2 || events[0].Event != "cli_signin.approve" || events[1].Event != "token.create" {
		t.Fatalf("events = %+v", events)
	}
	if e := events[0]; e.AccountID != 1 || e.AccountName != "alice" || e.SessionID != f.alice.SessionID || e.SourceIP != testIP || e.Interface != "web" {
		t.Errorf("approve event = %+v", e)
	}
	if e := events[1]; e.TokenID != p.TokenID || e.AccountID != 1 || e.Interface != "cli" {
		t.Errorf("token event = %+v", e)
	}
	for _, e := range events {
		var d eventDetails
		if err := json.Unmarshal(e.Details, &d); err != nil || d.SignInID != c.ID || d.ClientLabel == "" || strings.Contains(string(e.Details), c.PollSecret) {
			t.Errorf("details = %s, %v", e.Details, err)
		}
	}
}

func TestCollectTwiceGivesOneToken(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	f.approve(c.ID)
	if _, err := f.collect(c); err != nil {
		t.Fatal(err)
	}
	_, err := f.collect(c)
	wantCode(t, err, contract.Conflict)
	f.now = f.now.Add(time.Hour)
	_, err = f.collect(c)
	wantCode(t, err, contract.Conflict)
	if n := f.tokenCount(); n != 1 {
		t.Errorf("%d tokens", n)
	}
}

func TestParallelCollectsGiveOneToken(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	f.approve(c.ID)
	var wg sync.WaitGroup
	results := make(chan Collected, 8)
	for range 8 {
		wg.Go(func() {
			got, err := f.collect(c)
			if err == nil {
				results <- got
			} else if contract.CodeOf(err) != contract.Conflict {
				t.Errorf("Collect: %v", err)
			}
		})
	}
	wg.Wait()
	if len(results) != 1 || f.tokenCount() != 1 {
		t.Errorf("%d answers with a token, %d tokens", len(results), f.tokenCount())
	}
}

func TestWrongPollSecret(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	f.approve(c.ID)
	ctx := context.Background()
	_, wrong := f.svc.Collect(ctx, c.ID, "nope", testIP)
	wantCode(t, wrong, contract.Forbidden)
	_, unknown := f.svc.Collect(ctx, "nope", c.PollSecret, testIP)
	wantCode(t, unknown, contract.Forbidden)
	if wrong.Error() != unknown.Error() {
		t.Errorf("answers differ: %q and %q", wrong, unknown)
	}
	if n := f.failures.Failures(testIP).Count; n != 2 {
		t.Errorf("%d failures counted, want 2", n)
	}
	_, err := f.svc.Collect(ctx, c.ID, " ", testIP)
	wantCode(t, err, contract.InvalidInput)
	f.svc.Lockout = refusingLimiter{}
	_, err = f.svc.Collect(ctx, c.ID, "nope", testIP)
	wantCode(t, err, contract.RateLimited)
	if n := f.failures.Failures(testIP).Count; n != 2 {
		t.Errorf("a failure during the lockout was counted")
	}
	if f.tokenCount() != 0 {
		t.Error("a wrong secret issued a token")
	}
	if got, err := f.collect(c); err != nil || got.Token == "" {
		t.Errorf("the right secret during a lockout: %+v, %v", got, err)
	}
}

func TestExpiry(t *testing.T) {
	f := newFixture(t)
	pending, approved := f.create(), f.create()
	f.approve(approved.ID)
	f.now = f.now.Add(Lifetime - time.Millisecond)
	f.wantStatus(pending, StatusPending)
	f.now = f.now.Add(time.Millisecond)
	f.wantStatus(pending, StatusExpired)
	f.wantStatus(approved, StatusExpired)
	_, err := f.svc.Approve(context.Background(), f.session(f.now), pending.ID, testIP)
	wantCode(t, err, contract.Conflict)
	if f.tokenCount() != 0 {
		t.Error("an expired sign-in issued a token")
	}
}

func TestReject(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	got, err := f.svc.Reject(context.Background(), f.alice, c.ID)
	if err != nil || got.Status != StatusRejected {
		t.Fatalf("Reject = %+v, %v", got, err)
	}
	f.wantStatus(c, StatusRejected)
	_, err = f.svc.Approve(context.Background(), f.alice, c.ID, testIP)
	wantCode(t, err, contract.Conflict)
	if len(f.events()) != 0 || f.tokenCount() != 0 {
		t.Error("a rejected sign-in left an approval or a token")
	}
}

func TestDecidingNeedsARecentReauth(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	ctx := context.Background()
	other := f.session(f.now)
	f.exec(`UPDATE web_session SET revoked_at = 1 WHERE id = ?`, other.SessionID)
	for name, p := range map[string]auth.Principal{
		"stale re-auth":   f.session(f.now.Add(-5*time.Minute - time.Millisecond)),
		"signed out":      other,
		"bearer token":    {AccountID: 1, Kind: auth.KindHuman, Name: "alice", TokenID: 7, Scope: auth.ScopeFull},
		"another account": {AccountID: 2, Kind: auth.KindHuman, Name: "bob", SessionID: f.alice.SessionID, Scope: auth.ScopeFull},
		"agent":           {AccountID: 1, Kind: auth.KindAgent, Name: "robot", SessionID: f.alice.SessionID},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.Approve(ctx, p, c.ID, testIP)
			wantCode(t, err, contract.Forbidden)
			_, err = f.svc.Reject(ctx, p, c.ID)
			wantCode(t, err, contract.Forbidden)
		})
	}
	f.wantStatus(c, StatusPending)
	if len(f.events()) != 0 {
		t.Error("a refused approval was logged as an approval")
	}
	if _, err := f.svc.Approve(ctx, f.session(f.now.Add(-5*time.Minute)), c.ID, testIP); err != nil {
		t.Errorf("re-auth exactly 5 minutes ago: %v", err)
	}
}

func TestUnknownSignIn(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Get(ctx, f.alice, "nope")
	wantCode(t, err, contract.NotFound)
	_, err = f.svc.Approve(ctx, f.alice, "nope", testIP)
	wantCode(t, err, contract.NotFound)
	_, err = f.svc.Reject(ctx, f.alice, "nope")
	wantCode(t, err, contract.NotFound)
	_, err = f.svc.Get(ctx, auth.Principal{AccountID: 1, Kind: auth.KindHuman, TokenID: 7}, "nope")
	wantCode(t, err, contract.Forbidden)
}

func TestDisabledApproverGetsNoToken(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	f.approve(c.ID)
	f.exec(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = 1`)
	_, err := f.collect(c)
	wantCode(t, err, contract.AccountDisabled)
	if f.tokenCount() != 0 {
		t.Error("a disabled account got a token")
	}
}

func TestApprovalFromAnOlderEpochIsExpired(t *testing.T) {
	f := newFixture(t)
	c := f.create()
	f.approve(c.ID)
	f.exec(`UPDATE instance SET epoch = 2`)
	f.wantStatus(c, StatusExpired)
}

func TestCollectWaitsForTheDecision(t *testing.T) {
	f := newFixture(t)
	f.svc.Wait = MaxWait
	c := f.create()
	type answer struct {
		got Collected
		err error
	}
	done := make(chan answer, 1)
	go func() {
		got, err := f.collect(c)
		done <- answer{got, err}
	}()
	select {
	case a := <-done:
		t.Fatalf("answered before the decision: %+v", a)
	case <-time.After(50 * time.Millisecond):
	}
	f.approve(c.ID)
	select {
	case a := <-done:
		if a.err != nil || a.got.Token == "" {
			t.Fatalf("Collect = %+v, %v", a.got, a.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the approval did not wake the waiting client")
	}
}

func TestCollectStopsWhenTheClientLeaves(t *testing.T) {
	f := newFixture(t)
	f.svc.Wait = MaxWait
	c := f.create()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got, err := f.svc.Collect(ctx, c.ID, c.PollSecret, testIP)
	if err != nil || got.Status != StatusPending {
		t.Errorf("Collect = %+v, %v", got, err)
	}
}
