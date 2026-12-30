package token

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t      *testing.T
	st     *store.Store
	svc    *Service
	now    time.Time
	itime  int64
	counts *auth.FailureCounter
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start, itime: 5000, counts: auth.NewFailureCounter()}
	f.svc = NewService(st, func() int64 { return f.itime })
	f.svc.Now = func() time.Time { return f.now }
	f.svc.Failures = f.counts
	f.svc.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return f
}

func (f *fixture) account(name, kind string) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, ?)`, name, name, kind, start.UnixMilli())
	if err != nil {
		f.t.Fatalf("insert account: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) disable(id int64) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(`UPDATE account SET state = 'disabled', disabled_at = ? WHERE id = ?`, start.UnixMilli(), id); err != nil {
		f.t.Fatalf("disable account: %v", err)
	}
}

func (f *fixture) issue(accountID int64) Issued {
	f.t.Helper()
	issued, err := f.svc.Issue(context.Background(), accountID, "cli on laptop", time.Time{}, 0)
	if err != nil {
		f.t.Fatalf("Issue: %v", err)
	}
	return issued
}

func (f *fixture) present(plain string, src Source) (auth.Principal, error) {
	return f.svc.Authenticate(context.Background(), Presented{Token: plain, Source: src, ClientVersion: "1.2.3", SourceIP: "127.0.0.1"})
}

type tokenRow struct {
	hash          []byte
	hint          string
	label         sql.NullString
	createdBy     sql.NullInt64
	expiresAt     sql.NullInt64
	revokedAt     sql.NullInt64
	revokedBy     sql.NullInt64
	lastUsedAt    sql.NullInt64
	clientVersion sql.NullString
}

func (f *fixture) tokenRow(id int64) tokenRow {
	f.t.Helper()
	var r tokenRow
	err := f.st.Task.Reader.QueryRow(`SELECT token_hash, hint, label, created_by, expires_at, revoked_at, revoked_by, last_used_at, last_client_version FROM api_token WHERE id = ?`, id).
		Scan(&r.hash, &r.hint, &r.label, &r.createdBy, &r.expiresAt, &r.revokedAt, &r.revokedBy, &r.lastUsedAt, &r.clientVersion)
	if err != nil {
		f.t.Fatalf("read token row: %v", err)
	}
	return r
}

func (f *fixture) lastActive(accountID int64) (sql.NullInt64, sql.NullInt64) {
	f.t.Helper()
	var itime, at sql.NullInt64
	if err := f.st.Task.Reader.QueryRow(`SELECT last_active_itime, last_active_at FROM account WHERE id = ?`, accountID).Scan(&itime, &at); err != nil {
		f.t.Fatalf("read account: %v", err)
	}
	return itime, at
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error %v has code %q, want %q", err, got, code)
	}
}

func TestIssueStoresOnlyTheHash(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued, err := f.svc.Issue(context.Background(), alice, "  cli on laptop  ", start.Add(time.Hour), alice)
	if err != nil {
		t.Fatal(err)
	}
	if !WellFormed(issued.Token) || issued.ID == 0 || issued.Hint != Hint(issued.Token) {
		t.Fatalf("issued = %+v", issued)
	}
	row := f.tokenRow(issued.ID)
	if !bytes.Equal(row.hash, Hash(issued.Token)) || bytes.Equal(row.hash, []byte(issued.Token)) {
		t.Fatal("stored hash is not the SHA-256 of the token")
	}
	if row.hint != issued.Hint || row.label.String != "cli on laptop" || row.createdBy.Int64 != alice {
		t.Fatalf("row = %+v", row)
	}
	if row.expiresAt.Int64 != start.Add(time.Hour).UnixMilli() {
		t.Fatalf("expires_at = %v", row.expiresAt)
	}
	var plainCount int
	if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM api_token WHERE instr(CAST(token_hash AS TEXT), ?) > 0 OR instr(hint, ?) > 0 OR instr(COALESCE(label, ''), ?) > 0`, issued.Token, issued.Token, issued.Token).Scan(&plainCount); err != nil {
		t.Fatal(err)
	}
	if plainCount != 0 {
		t.Fatal("the plain token is stored")
	}
}

func TestIssueWithoutOptionalFields(t *testing.T) {
	f := newFixture(t)
	bot := f.account("claude@feat-login", "agent")
	issued, err := f.svc.Issue(context.Background(), bot, "", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	row := f.tokenRow(issued.ID)
	if row.label.Valid || row.createdBy.Valid || row.expiresAt.Valid {
		t.Fatalf("row = %+v", row)
	}
}

func TestIssueRefusals(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	gone := f.account("old@wt", "agent")
	f.disable(gone)
	ctx := context.Background()

	_, err := f.svc.Issue(ctx, 999, "", time.Time{}, 0)
	wantCode(t, err, contract.NotFound)
	_, err = f.svc.Issue(ctx, gone, "", time.Time{}, 0)
	wantCode(t, err, contract.AccountDisabled)
	_, err = f.svc.Issue(ctx, alice, "", start, 0)
	wantCode(t, err, contract.InvalidInput)
	_, err = f.svc.Issue(ctx, alice, "", start.Add(-time.Second), 0)
	wantCode(t, err, contract.InvalidInput)
	_, err = f.svc.Issue(ctx, alice, strings.Repeat("é", MaxLabelRunes+1), time.Time{}, 0)
	wantCode(t, err, contract.TooLarge)
	if _, err := f.svc.Issue(ctx, alice, strings.Repeat("é", MaxLabelRunes), time.Time{}, 0); err != nil {
		t.Fatalf("label of exactly %d characters: %v", MaxLabelRunes, err)
	}
}

func TestAuthenticateValidToken(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued := f.issue(alice)
	p, err := f.present(issued.Token, SourceStore)
	if err != nil {
		t.Fatal(err)
	}
	want := auth.Principal{AccountID: alice, Kind: auth.KindHuman, Name: "alice", TokenID: issued.ID, Scope: auth.ScopeFull}
	if p != want {
		t.Fatalf("principal = %+v, want %+v", p, want)
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 0 {
		t.Fatalf("a valid token counted %d failures", got)
	}
}

func TestAuthenticateAgentKind(t *testing.T) {
	f := newFixture(t)
	bot := f.account("claude@feat-login", "agent")
	p, err := f.present(f.issue(bot).Token, SourceFlag)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != auth.KindAgent || p.Name != "claude@feat-login" || p.Scope != auth.ScopeFull {
		t.Fatalf("principal = %+v", p)
	}
}

func TestEnvironmentTokenGetsNoAdminScope(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	plain := f.issue(alice).Token
	for _, src := range []Source{SourceEnv, ""} {
		p, err := f.present(plain, src)
		if err != nil {
			t.Fatal(err)
		}
		if p.Scope != auth.ScopeNoAdmin || p.CanAdminister() {
			t.Fatalf("source %q: scope = %q", src, p.Scope)
		}
	}
	p, err := f.present(plain, SourceStore)
	if err != nil {
		t.Fatal(err)
	}
	if !p.CanAdminister() {
		t.Fatal("a stored human token lost administrative scope")
	}
}

func TestAuthenticateRejections(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	bot := f.account("claude@wt", "agent")
	ctx := context.Background()

	unknown, _, _ := New()
	revoked := f.issue(alice)
	if err := f.svc.Revoke(ctx, revoked.ID, alice); err != nil {
		t.Fatal(err)
	}
	expiring, err := f.svc.Issue(ctx, alice, "", start.Add(time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	disabled := f.issue(bot)
	f.disable(bot)

	cases := []struct {
		name  string
		token string
		at    time.Time
		code  contract.Code
	}{
		{"empty", "", start, contract.IdentityNotResolved},
		{"malformed", "jbt_short", start, contract.IdentityNotResolved},
		{"unknown", unknown, start, contract.IdentityNotResolved},
		{"revoked", revoked.Token, start, contract.IdentityNotResolved},
		{"expired at the instant", expiring.Token, start.Add(time.Hour), contract.IdentityNotResolved},
		{"expired later", expiring.Token, start.Add(2 * time.Hour), contract.IdentityNotResolved},
		{"disabled account", disabled.Token, start, contract.AccountDisabled},
	}
	for i, c := range cases {
		f.now = c.at
		p, err := f.present(c.token, SourceStore)
		if err == nil {
			t.Fatalf("%s: accepted as %+v", c.name, p)
		}
		wantCode(t, err, c.code)
		if p != (auth.Principal{}) {
			t.Fatalf("%s: principal %+v returned with an error", c.name, p)
		}
		if got := f.counts.Failures("127.0.0.1").Count; got != i+1 {
			t.Fatalf("%s: failure count = %d, want %d", c.name, got, i+1)
		}
	}
	f.now = start.Add(time.Hour - time.Millisecond)
	if _, err := f.present(expiring.Token, SourceStore); err != nil {
		t.Fatalf("token one millisecond before expiry: %v", err)
	}
}

func TestDisabledMessageDiffersFromUnauthenticated(t *testing.T) {
	f := newFixture(t)
	bot := f.account("claude@wt", "agent")
	plain := f.issue(bot).Token
	f.disable(bot)
	_, err := f.present(plain, SourceStore)
	if contract.CodeOf(err) != contract.AccountDisabled || contract.AccountDisabled.HTTPStatus() == contract.IdentityNotResolved.HTTPStatus() {
		t.Fatalf("disabled account error = %v", err)
	}
}

func TestRevokeWritesSecurityStoreFirst(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued := f.issue(alice)
	f.now = start.Add(time.Minute)
	if err := f.svc.Revoke(context.Background(), issued.ID, alice); err != nil {
		t.Fatal(err)
	}
	row := f.tokenRow(issued.ID)
	if row.revokedAt.Int64 != f.now.UnixMilli() || row.revokedBy.Int64 != alice {
		t.Fatalf("row = %+v", row)
	}
	var revoked []store.RevokedCredential
	var events []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		if revoked, err = sec.RevokedCredentials(context.Background()); err != nil {
			return err
		}
		events, err = sec.Events(context.Background())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0].Kind != store.CredentialToken || !bytes.Equal(revoked[0].Ref, Hash(issued.Token)) || !revoked[0].RevokedAt.Equal(f.now) {
		t.Fatalf("revoked = %+v", revoked)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	ev := events[0]
	if ev.Event != EventRevoke || ev.AccountID != alice || ev.AccountName != "alice" || ev.TokenID != issued.ID || !ev.At.Equal(f.now) {
		t.Fatalf("event = %+v", ev)
	}
	var details map[string]int64
	if err := json.Unmarshal(ev.Details, &details); err != nil || details["revoked_by"] != alice {
		t.Fatalf("details = %s", ev.Details)
	}
	if bytes.Contains(ev.Details, []byte(issued.Token)) {
		t.Fatal("the security event holds the token")
	}
}

func TestRevokeIsIdempotentAndSystemRevokeHasNoActor(t *testing.T) {
	f := newFixture(t)
	bot := f.account("claude@wt", "agent")
	issued := f.issue(bot)
	ctx := context.Background()
	if err := f.svc.Revoke(ctx, issued.ID, 0); err != nil {
		t.Fatal(err)
	}
	first := f.tokenRow(issued.ID)
	f.now = start.Add(time.Hour)
	if err := f.svc.Revoke(ctx, issued.ID, 0); err != nil {
		t.Fatal(err)
	}
	again := f.tokenRow(issued.ID)
	if again.revokedAt != first.revokedAt || again.revokedBy.Valid {
		t.Fatalf("second revoke changed the row: %+v -> %+v", first, again)
	}
	var events []store.SecurityEvent
	if err := f.st.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		events, err = sec.Events(ctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || string(events[0].Details) != "{}" {
		t.Fatalf("events = %+v", events)
	}
}

func TestRevokeUnknownToken(t *testing.T) {
	f := newFixture(t)
	wantCode(t, f.svc.Revoke(context.Background(), 42, 0), contract.NotFound)
}

func TestRevokeStopsAtSecurityFailure(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued := f.issue(alice)
	if err := f.st.Security.Writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Revoke(context.Background(), issued.ID, alice); err == nil {
		t.Fatal("revoke succeeded without the security store")
	}
	if row := f.tokenRow(issued.ID); row.revokedAt.Valid {
		t.Fatal("the task store was changed although the security write failed")
	}
}

func TestLastUsedIsThrottledPerToken(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	one := f.issue(alice)
	two := f.issue(alice)
	ctx := context.Background()
	use := func(plain, version string) {
		t.Helper()
		if _, err := f.svc.Authenticate(ctx, Presented{Token: plain, Source: SourceStore, ClientVersion: version}); err != nil {
			t.Fatal(err)
		}
	}

	use(one.Token, "1.0.0")
	row := f.tokenRow(one.ID)
	if row.lastUsedAt.Int64 != start.UnixMilli() || row.clientVersion.String != "1.0.0" {
		t.Fatalf("first use: %+v", row)
	}
	itime, at := f.lastActive(alice)
	if itime.Int64 != 5000 || at.Int64 != start.UnixMilli() {
		t.Fatalf("account activity = %v %v", itime, at)
	}

	f.now = start.Add(59 * time.Second)
	f.itime = 5059
	use(one.Token, "1.0.1")
	row = f.tokenRow(one.ID)
	if row.lastUsedAt.Int64 != start.UnixMilli() || row.clientVersion.String != "1.0.0" {
		t.Fatalf("use within a minute wrote: %+v", row)
	}
	if itime, _ := f.lastActive(alice); itime.Int64 != 5000 {
		t.Fatalf("account activity written within a minute: %v", itime)
	}

	use(two.Token, "2.0.0")
	if row := f.tokenRow(two.ID); row.lastUsedAt.Int64 != f.now.UnixMilli() {
		t.Fatalf("another token is throttled by the first: %+v", row)
	}
	if itime, _ := f.lastActive(alice); itime.Int64 != 5059 {
		t.Fatalf("account activity from the second token = %v", itime)
	}

	f.now = start.Add(time.Minute)
	f.itime = 5060
	use(one.Token, "")
	row = f.tokenRow(one.ID)
	if row.lastUsedAt.Int64 != f.now.UnixMilli() || row.clientVersion.String != "1.0.0" {
		t.Fatalf("use after a minute: %+v", row)
	}
	if itime, at := f.lastActive(alice); itime.Int64 != 5060 || at.Int64 != f.now.UnixMilli() {
		t.Fatalf("account activity after a minute = %v %v", itime, at)
	}
}

func TestLastUsedReadsTheInstanceClockOutsideTheTransaction(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued := f.issue(alice)
	calls := 0
	f.svc.ITime = func() int64 {
		calls++
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := f.st.WriteTx(ctx, func(*store.Queries) error { return nil }); err != nil {
			t.Errorf("the writer is held while the instance clock is read: %v", err)
		}
		return 77
	}
	if _, err := f.present(issued.Token, SourceStore); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("instance clock reads = %d, want 1", calls)
	}
	if itime, _ := f.lastActive(alice); itime.Int64 != 77 {
		t.Errorf("account activity = %v, want 77", itime)
	}
}

func TestOverlongClientVersionIsNotStored(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued := f.issue(alice)
	if _, err := f.svc.Authenticate(context.Background(), Presented{Token: issued.Token, ClientVersion: strings.Repeat("9", MaxClientVersion+1)}); err != nil {
		t.Fatal(err)
	}
	if row := f.tokenRow(issued.ID); row.clientVersion.Valid || !row.lastUsedAt.Valid {
		t.Fatalf("row = %+v", row)
	}
}

func TestStoreFailureIsInternalAndNotCounted(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	issued := f.issue(alice)
	if err := f.st.Task.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := f.present(issued.Token, SourceStore)
	if err == nil || contract.CodeOf(err) != contract.Internal {
		t.Fatalf("err = %v", err)
	}
	if errors.Is(err, errInvalidToken) || f.counts.Failures("127.0.0.1").Count != 0 {
		t.Fatal("a store failure counted as a failed authentication")
	}
}

func TestCheckFollowsAuthenticateWithoutCountingAsUse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bot := f.account("alice", "human"), f.account("claude@wt", "agent")
	revoked, disabled := f.issue(alice), f.issue(bot)
	if err := f.svc.Revoke(ctx, revoked.ID, alice); err != nil {
		t.Fatal(err)
	}
	f.disable(bot)
	expiring, err := f.svc.Issue(ctx, alice, "", start.Add(time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		id      int64
		account int64
		at      time.Duration
		code    contract.Code
	}{
		{"valid", expiring.ID, alice, time.Hour - time.Millisecond, ""},
		{"expired", expiring.ID, alice, time.Hour, contract.IdentityNotResolved},
		{"revoked", revoked.ID, alice, 0, contract.IdentityNotResolved},
		{"unknown", 999, alice, 0, contract.IdentityNotResolved},
		{"another account", expiring.ID, bot, 0, contract.IdentityNotResolved},
		{"disabled account", disabled.ID, bot, 0, contract.AccountDisabled},
	}
	for _, tc := range cases {
		f.now = start.Add(tc.at)
		err := f.svc.Check(ctx, tc.id, tc.account)
		if (tc.code == "" && err != nil) || (tc.code != "" && contract.CodeOf(err) != tc.code) {
			t.Errorf("%s: err = %v, want code %q", tc.name, err, tc.code)
		}
	}
	if row := f.tokenRow(expiring.ID); row.lastUsedAt.Valid {
		t.Errorf("last used = %+v, want none", row.lastUsedAt)
	}
	if itime, at := f.lastActive(alice); itime.Valid || at.Valid {
		t.Errorf("last active = %+v, %+v, want none", itime, at)
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 0 {
		t.Errorf("failures counted = %d, want 0", got)
	}
	if err := f.st.Task.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Check(ctx, expiring.ID, alice); contract.CodeOf(err) != contract.Internal {
		t.Errorf("store failure: err = %v, want an internal error", err)
	}
}
