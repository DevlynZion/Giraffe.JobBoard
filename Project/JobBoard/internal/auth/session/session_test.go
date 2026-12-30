package session

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t      *testing.T
	st     *store.Store
	svc    *Service
	now    time.Time
	counts *auth.FailureCounter
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start, counts: auth.NewFailureCounter()}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.svc = NewService(st, func() int64 { return 42 })
	f.svc.Now = func() time.Time { return f.now }
	f.svc.Failures = f.counts
	f.svc.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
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

func (f *fixture) create(accountID int64) Created {
	f.t.Helper()
	c, err := f.svc.Create(context.Background(), accountID, Client{SourceIP: "127.0.0.1", UserAgent: "Firefox/140"})
	if err != nil {
		f.t.Fatalf("Create: %v", err)
	}
	return c
}

func (f *fixture) present(value string) (auth.Principal, error) {
	return f.svc.Authenticate(context.Background(), Presented{Value: value, SourceIP: "127.0.0.1"})
}

func TestCookieFlags(t *testing.T) {
	expires := start.Add(AbsoluteLifetime)
	c := Cookie("value", expires, true)
	if c.Name != "jb_session" || c.Value != "value" || c.Path != "/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || !c.Expires.Equal(expires) {
		t.Fatalf("cookie = %+v", c)
	}
	if Cookie("value", expires, false).Secure {
		t.Fatal("Secure set when asked not to")
	}
	line := c.String()
	for _, want := range []string{"jb_session=value", "Path=/", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !bytes.Contains([]byte(line), []byte(want)) {
			t.Errorf("Set-Cookie %q lacks %q", line, want)
		}
	}
}

func TestSecureExceptOnLoopback(t *testing.T) {
	cases := []struct {
		host   string
		remote string
		tls    bool
		want   bool
	}{
		{"localhost:7744", "127.0.0.1:50000", false, false},
		{"LOCALHOST:7744", "127.0.0.1:50000", false, false},
		{"127.0.0.1:7744", "127.0.0.1:50000", false, false},
		{"[::1]:7744", "127.0.0.1:50000", false, false},
		{"localhost", "127.0.0.1:50000", false, false},
		{"board.example.com:7744", "127.0.0.1:50000", false, true},
		{"192.168.1.10:7744", "127.0.0.1:50000", false, true},
		{"localhost:7744", "127.0.0.1:50000", true, true},
		{"localhost:7744", "[::1]:50000", false, false},
		{"localhost:7744", "192.0.2.7:50000", false, true},
		{"localhost:7744", "", false, true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = c.host
		r.RemoteAddr = c.remote
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if got := SecureFor(r); got != c.want {
			t.Errorf("SecureFor(%q from %q, tls=%v) = %v, want %v", c.host, c.remote, c.tls, got, c.want)
		}
	}
}

func TestCSRFTokenIsHMACOfTheCookie(t *testing.T) {
	value, _ := NewValue()
	mac := hmac.New(sha256.New, []byte(value))
	mac.Write([]byte("csrf"))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if got := CSRFToken(value); got != want {
		t.Fatalf("CSRFToken = %q, want %q", got, want)
	}
	other, _ := NewValue()
	if CSRFToken(other) == want {
		t.Fatal("two cookies share a CSRF token")
	}
	if !ValidCSRF(value, want) || !ValidCSRF(value, " "+want+" ") {
		t.Fatal("the right token is refused")
	}
	for _, bad := range []string{"", "x", CSRFToken(other), want[:len(want)-1]} {
		if ValidCSRF(value, bad) {
			t.Errorf("ValidCSRF accepted %q", bad)
		}
	}
	if ValidCSRF("", CSRFToken("")) {
		t.Fatal("a token is valid without a cookie")
	}
}

func TestValueShape(t *testing.T) {
	value, hash := NewValue()
	if !WellFormed(value) || len(value) != ValueLength {
		t.Fatalf("value %q is not well formed", value)
	}
	sum := sha256.Sum256([]byte(value))
	if !bytes.Equal(hash, sum[:]) {
		t.Fatal("hash is not SHA-256 of the value")
	}
	for _, bad := range []string{"", "short", value + "a", value[:42] + "+"} {
		if WellFormed(bad) {
			t.Errorf("WellFormed(%q)", bad)
		}
	}
}

func TestCreateStoresOnlyTheHash(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	c := f.create(alice)
	if c.CSRFToken != CSRFToken(c.Value) || !c.ExpiresAt.Equal(start.Add(AbsoluteLifetime)) {
		t.Fatalf("created = %+v", c)
	}
	var hash []byte
	var epoch, createdAt, expiresAt int64
	var lastSeen, lastReauth sql.NullInt64
	var ip, ua sql.NullString
	err := f.st.Task.Writer.QueryRow(`SELECT session_hash, epoch, created_at, expires_at, last_seen_at, last_reauth_at, source_ip, user_agent FROM web_session WHERE id = ?`, c.ID).
		Scan(&hash, &epoch, &createdAt, &expiresAt, &lastSeen, &lastReauth, &ip, &ua)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(hash, Hash(c.Value)) || bytes.Contains(hash, []byte(c.Value)) {
		t.Fatal("stored hash is not SHA-256 of the cookie")
	}
	if epoch != 1 || createdAt != start.UnixMilli() || expiresAt != start.Add(7*24*time.Hour).UnixMilli() {
		t.Fatalf("epoch %d created %d expires %d", epoch, createdAt, expiresAt)
	}
	if lastSeen.Int64 != start.UnixMilli() || lastReauth.Int64 != start.UnixMilli() {
		t.Fatalf("last seen %v reauth %v", lastSeen, lastReauth)
	}
	if ip.String != "127.0.0.1" || ua.String != "Firefox/140" {
		t.Fatalf("source %v agent %v", ip, ua)
	}
}

func TestCreateRefusesAgentsAndDisabledAccounts(t *testing.T) {
	f := newFixture(t)
	agent := f.account("claude@wt", "agent")
	if _, err := f.svc.Create(context.Background(), agent, Client{}); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("agent: %v", err)
	}
	bob := f.account("bob", "human")
	f.exec(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = ?`, bob)
	if _, err := f.svc.Create(context.Background(), bob, Client{}); contract.CodeOf(err) != contract.AccountDisabled {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := f.svc.Create(context.Background(), 999, Client{}); contract.CodeOf(err) != contract.NotFound {
		t.Fatalf("missing: %v", err)
	}
}

func TestAuthenticateGivesAFullScopeHumanPrincipal(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	c := f.create(alice)
	p, err := f.present(c.Value)
	if err != nil {
		t.Fatal(err)
	}
	want := auth.Principal{AccountID: alice, Kind: auth.KindHuman, Name: "alice", SessionID: c.ID, Scope: auth.ScopeFull}
	if p != want {
		t.Fatalf("principal = %+v, want %+v", p, want)
	}
}

func TestSessionFromAnOldEpochIsRejected(t *testing.T) {
	f := newFixture(t)
	c := f.create(f.account("alice", "human"))
	f.exec(`UPDATE instance SET epoch = 2`)
	if _, err := f.present(c.Value); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("old epoch: %v", err)
	}
}

func TestIdleTimeout(t *testing.T) {
	f := newFixture(t)
	c := f.create(f.account("alice", "human"))
	f.now = start.Add(IdleTimeout - time.Minute)
	if _, err := f.present(c.Value); err != nil {
		t.Fatalf("just before idle: %v", err)
	}
	f.now = f.now.Add(IdleTimeout - time.Millisecond)
	if _, err := f.present(c.Value); err != nil {
		t.Fatalf("seen again within 12 h: %v", err)
	}
	f.now = f.now.Add(IdleTimeout)
	if _, err := f.present(c.Value); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("after 12 h idle: %v", err)
	}
}

func TestAbsoluteLifetime(t *testing.T) {
	f := newFixture(t)
	c := f.create(f.account("alice", "human"))
	for f.now = start; f.now.Before(start.Add(AbsoluteLifetime)); f.now = f.now.Add(11 * time.Hour) {
		if _, err := f.present(c.Value); err != nil {
			t.Fatalf("at %v: %v", f.now.Sub(start), err)
		}
	}
	f.now = start.Add(AbsoluteLifetime - 3*time.Hour)
	if _, err := f.present(c.Value); err != nil {
		t.Fatalf("3 h before the end: %v", err)
	}
	f.now = start.Add(AbsoluteLifetime)
	if _, err := f.present(c.Value); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("after 7 days: %v", err)
	}
}

func TestRejectedSessions(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	revoked := f.create(alice)
	f.exec(`UPDATE web_session SET revoked_at = 1 WHERE id = ?`, revoked.ID)
	unknown, _ := NewValue()
	for name, value := range map[string]string{"revoked": revoked.Value, "unknown": unknown, "malformed": "jbt_nope", "empty": ""} {
		if _, err := f.present(value); contract.CodeOf(err) != contract.IdentityNotResolved {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 4 {
		t.Fatalf("failures counted = %d, want 4", got)
	}
}

func TestDisabledAccountSession(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	c := f.create(alice)
	f.exec(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = ?`, alice)
	if _, err := f.present(c.Value); contract.CodeOf(err) != contract.AccountDisabled {
		t.Fatalf("disabled: %v", err)
	}
}

func TestLastSeenAndActivityAreTouchedAtMostOncePerMinute(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	c := f.create(alice)
	f.now = start.Add(30 * time.Second)
	if _, err := f.present(c.Value); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSeen(c.ID); got != start.UnixMilli() {
		t.Fatalf("touched within a minute of creation: %d", got)
	}
	f.now = start.Add(2 * time.Minute)
	if _, err := f.present(c.Value); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSeen(c.ID); got != f.now.UnixMilli() {
		t.Fatalf("last seen = %d, want %d", got, f.now.UnixMilli())
	}
	var itime, at sql.NullInt64
	if err := f.st.Task.Writer.QueryRow(`SELECT last_active_itime, last_active_at FROM account WHERE id = ?`, alice).Scan(&itime, &at); err != nil {
		t.Fatal(err)
	}
	if itime.Int64 != 42 || at.Int64 != f.now.UnixMilli() {
		t.Fatalf("activity itime %v at %v", itime, at)
	}
}

func TestLastSeenReadsTheInstanceClockOutsideTheTransaction(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	c := f.create(alice)
	f.now = start.Add(2 * time.Minute)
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
	if _, err := f.present(c.Value); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("instance clock reads = %d, want 1", calls)
	}
	var itime sql.NullInt64
	if err := f.st.Task.Writer.QueryRow(`SELECT last_active_itime FROM account WHERE id = ?`, alice).Scan(&itime); err != nil {
		t.Fatal(err)
	}
	if itime.Int64 != 77 {
		t.Errorf("account activity = %v, want 77", itime)
	}
}

func (f *fixture) lastSeen(id int64) int64 {
	f.t.Helper()
	var v int64
	if err := f.st.Task.Writer.QueryRow(`SELECT last_seen_at FROM web_session WHERE id = ?`, id).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func TestReauthRecordsTheTime(t *testing.T) {
	f := newFixture(t)
	c := f.create(f.account("alice", "human"))
	at := start.Add(time.Hour)
	if err := f.svc.Reauth(context.Background(), c.ID, at); err != nil {
		t.Fatal(err)
	}
	var v int64
	if err := f.st.Task.Writer.QueryRow(`SELECT last_reauth_at FROM web_session WHERE id = ?`, c.ID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != at.UnixMilli() {
		t.Fatalf("last_reauth_at = %d", v)
	}
	if err := f.svc.Reauth(context.Background(), 999, at); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestEndedSessionIsRefused(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	ended, other := f.create(alice), f.create(alice)
	for range 2 {
		if err := f.svc.End(context.Background(), ended.ID); err != nil {
			t.Fatalf("End: %v", err)
		}
	}
	if _, err := f.present(ended.Value); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("ended session: %v", err)
	}
	if _, err := f.present(other.Value); err != nil {
		t.Fatalf("another session of the account: %v", err)
	}
}

func TestExpiredCookieRemovesTheSessionCookie(t *testing.T) {
	c := ExpiredCookie(true)
	if c.Name != CookieName || c.Value != "" || c.Path != "/" || c.MaxAge >= 0 || !c.Expires.Before(start) || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v", c)
	}
}

func TestCheckFollowsAuthenticateWithoutCountingAsActivity(t *testing.T) {
	f := newFixture(t)
	alice, bob := f.account("alice", "human"), f.account("bob", "human")
	c, ended, disabled := f.create(alice), f.create(alice), f.create(bob)
	if err := f.svc.End(context.Background(), ended.ID); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = ?`, bob)
	cases := []struct {
		name    string
		id      int64
		account int64
		at      time.Duration
		code    contract.Code
	}{
		{"valid", c.ID, alice, 2 * TouchInterval, ""},
		{"just before idle", c.ID, alice, IdleTimeout - time.Millisecond, ""},
		{"idle although checked before", c.ID, alice, IdleTimeout, contract.IdentityNotResolved},
		{"ended", ended.ID, alice, 0, contract.IdentityNotResolved},
		{"unknown", 999, alice, 0, contract.IdentityNotResolved},
		{"another account", c.ID, bob, 0, contract.IdentityNotResolved},
		{"disabled account", disabled.ID, bob, 0, contract.AccountDisabled},
	}
	for _, tc := range cases {
		f.now = start.Add(tc.at)
		err := f.svc.Check(context.Background(), tc.id, tc.account)
		if (tc.code == "" && err != nil) || (tc.code != "" && contract.CodeOf(err) != tc.code) {
			t.Errorf("%s: err = %v, want code %q", tc.name, err, tc.code)
		}
	}
	if got := f.lastSeen(c.ID); got != start.UnixMilli() {
		t.Errorf("last seen = %d, want it unchanged at %d", got, start.UnixMilli())
	}
	var active sql.NullInt64
	if err := f.st.Task.Reader.QueryRow(`SELECT last_active_at FROM account WHERE id = ?`, alice).Scan(&active); err != nil || active.Valid {
		t.Errorf("last active = %+v (err %v), want none", active, err)
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 0 {
		t.Errorf("failures counted = %d, want 0", got)
	}
}

func TestCheckStoreFailureIsInternal(t *testing.T) {
	f := newFixture(t)
	c := f.create(f.account("alice", "human"))
	if err := f.st.Task.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Check(context.Background(), c.ID, c.AccountID); err == nil || contract.CodeOf(err) != contract.Internal {
		t.Fatalf("err = %v, want an internal error", err)
	}
}
