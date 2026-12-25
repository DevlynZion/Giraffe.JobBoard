package passkey

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

const port = 7744

type fixture struct {
	t        *testing.T
	st       *store.Store
	sessions *session.Service
	svc      *Service
	authn    *passkeytest.Authenticator
	now      time.Time
	counts   *auth.FailureCounter
	client   Client
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start, counts: auth.NewFailureCounter(), client: Client{SourceIP: "127.0.0.1", UserAgent: "Firefox/140"}}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.sessions = session.NewService(st, nil)
	f.sessions.Now = func() time.Time { return f.now }
	f.sessions.Logger = quiet
	f.svc = New(st, f.sessions)
	f.svc.Now = func() time.Time { return f.now }
	f.svc.Origins = []string{LocalOrigin(port)}
	f.svc.Failures = f.counts
	f.svc.Logger = quiet
	f.authn = passkeytest.New(LocalOrigin(port))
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

func (f *fixture) sessionFor(accountID int64) auth.Principal {
	f.t.Helper()
	created, err := f.sessions.Create(context.Background(), accountID, session.Client{SourceIP: f.client.SourceIP, UserAgent: f.client.UserAgent})
	if err != nil {
		f.t.Fatalf("sessions.Create: %v", err)
	}
	return auth.Principal{AccountID: accountID, Kind: auth.KindHuman, SessionID: created.ID, Scope: auth.ScopeFull}
}

func (f *fixture) register(accountID int64, name string) (Passkey, *passkeytest.Credential) {
	f.t.Helper()
	p := f.sessionFor(accountID)
	cer, err := f.svc.BeginRegistration(context.Background(), p, f.client)
	if err != nil {
		f.t.Fatalf("BeginRegistration: %v", err)
	}
	body, cred, err := f.authn.Register(cer.Options)
	if err != nil {
		f.t.Fatalf("authenticator register: %v", err)
	}
	pk, err := f.svc.FinishRegistration(context.Background(), p, cer.ID, name, body, f.client)
	if err != nil {
		f.t.Fatalf("FinishRegistration: %v", err)
	}
	return pk, cred
}

func (f *fixture) signIn() (SignIn, error) {
	f.t.Helper()
	cer, err := f.svc.BeginLogin(context.Background(), f.client)
	if err != nil {
		f.t.Fatalf("BeginLogin: %v", err)
	}
	body, err := f.authn.Assert(cer.Options)
	if err != nil {
		f.t.Fatalf("authenticator assert: %v", err)
	}
	return f.svc.FinishLogin(context.Background(), cer.ID, body, f.client)
}

func (f *fixture) events() []store.SecurityEvent {
	f.t.Helper()
	var evs []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		evs, err = sec.Events(context.Background())
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return evs
}

func (f *fixture) eventNames() []string {
	var names []string
	for _, ev := range f.events() {
		names = append(names, ev.Event)
	}
	return names
}

func TestRegisterThenSignIn(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	pk, cred := f.register(alice, "  Laptop  ")
	if pk.Name != "Laptop" || pk.ID == 0 {
		t.Fatalf("passkey = %+v", pk)
	}
	var stored []byte
	var account int64
	if err := f.st.Task.Writer.QueryRow(`SELECT credential_id, account_id FROM passkey WHERE id = ?`, pk.ID).Scan(&stored, &account); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, cred.ID) || account != alice {
		t.Fatal("stored credential does not match")
	}

	f.now = start.Add(time.Minute)
	in, err := f.signIn()
	if err != nil {
		t.Fatalf("FinishLogin: %v", err)
	}
	if in.AccountName != "alice" || in.PasskeyID != pk.ID || in.Session.AccountID != alice {
		t.Fatalf("sign-in = %+v", in)
	}
	p, err := f.sessions.Authenticate(context.Background(), session.Presented{Value: in.Session.Value})
	if err != nil || p.AccountID != alice || p.SessionID != in.Session.ID {
		t.Fatalf("session principal %+v, %v", p, err)
	}
	var count int64
	var lastUsed sql.NullInt64
	if err := f.st.Task.Writer.QueryRow(`SELECT sign_count, last_used_at FROM passkey WHERE id = ?`, pk.ID).Scan(&count, &lastUsed); err != nil {
		t.Fatal(err)
	}
	if count != 1 || lastUsed.Int64 != f.now.UnixMilli() {
		t.Fatalf("sign_count %d last_used %v", count, lastUsed)
	}
	evs := f.events()
	if len(evs) != 2 || evs[0].Event != EventAdd || evs[1].Event != EventSignInOK {
		t.Fatalf("events = %v", f.eventNames())
	}
	if evs[1].AccountName != "alice" || evs[1].SessionID != in.Session.ID || evs[1].SourceIP != "127.0.0.1" || evs[1].Interface != "web" {
		t.Fatalf("signin.ok = %+v", evs[1])
	}
}

func TestBackupEligibleFlagsAreKept(t *testing.T) {
	f := newFixture(t)
	f.authn.BackupEligible = true
	alice := f.account("alice", "human")
	f.register(alice, "Phone")
	if _, err := f.signIn(); err != nil {
		t.Fatalf("synced passkey: %v", err)
	}
}

func TestAgentAccountsCannotRegister(t *testing.T) {
	f := newFixture(t)
	agent := f.account("claude@wt", "agent")
	agentP := auth.Principal{AccountID: agent, Kind: auth.KindAgent, SessionID: 99}
	if _, err := f.svc.BeginRegistration(context.Background(), agentP, f.client); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("agent: %v", err)
	}
	bob := f.account("bob", "human")
	cer, err := f.svc.BeginRegistration(context.Background(), f.sessionFor(bob), f.client)
	if err != nil {
		t.Fatal(err)
	}
	body, _, _ := f.authn.Register(cer.Options)
	if _, err := f.svc.FinishRegistration(context.Background(), agentP, cer.ID, "x", body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("finishing another account's ceremony: %v", err)
	}
}

func TestRegistrationNeedsAWebSession(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	tokenP := auth.Principal{AccountID: alice, Kind: auth.KindHuman, TokenID: 3, Scope: auth.ScopeFull}
	if _, err := f.svc.BeginRegistration(context.Background(), tokenP, f.client); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("begin with a token: %v", err)
	}
	p := f.sessionFor(alice)
	cer, err := f.svc.BeginRegistration(context.Background(), p, f.client)
	if err != nil {
		t.Fatal(err)
	}
	body, _, _ := f.authn.Register(cer.Options)
	if _, err := f.svc.FinishRegistration(context.Background(), tokenP, cer.ID, "x", body, f.client); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("finish with a token: %v", err)
	}
	other := f.sessionFor(alice)
	if _, err := f.svc.FinishRegistration(context.Background(), other, cer.ID, "x", body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("finish from another session: %v", err)
	}
	if list, _ := f.svc.ListPasskeys(context.Background(), alice); len(list) != 0 {
		t.Fatalf("passkeys = %+v", list)
	}
	evs := f.events()
	if len(evs) != 0 {
		t.Fatalf("events = %v", f.eventNames())
	}
	pk, _ := f.register(alice, "Laptop")
	evs = f.events()
	if len(evs) != 1 || evs[0].Event != EventAdd || evs[0].SessionID == 0 {
		t.Fatalf("passkey.add = %+v (passkey %+v)", evs, pk)
	}
}

func TestRevokeNeedsAWebSession(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	pk, _ := f.register(alice, "Laptop")
	tokenP := auth.Principal{AccountID: alice, Kind: auth.KindHuman, TokenID: 3, Scope: auth.ScopeFull}
	if err := f.svc.RevokePasskey(context.Background(), tokenP, pk.ID); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("revoke with a token: %v", err)
	}
	if list, _ := f.svc.ListPasskeys(context.Background(), alice); len(list) != 1 || !list[0].RevokedAt.IsZero() {
		t.Fatalf("list = %+v", list)
	}
}

func TestRevokedPasskeyCannotSignIn(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	pk, cred := f.register(alice, "Laptop")
	p := f.sessionFor(alice)
	if err := f.svc.RevokePasskey(context.Background(), p, pk.ID); err != nil {
		t.Fatalf("RevokePasskey: %v", err)
	}
	if err := f.svc.RevokePasskey(context.Background(), p, pk.ID); err != nil {
		t.Fatalf("revoking again: %v", err)
	}
	var revoked []store.RevokedCredential
	_ = f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		revoked, err = sec.RevokedCredentials(context.Background())
		return err
	})
	if len(revoked) != 1 || revoked[0].Kind != store.CredentialPasskey || !bytes.Equal(revoked[0].Ref, cred.ID) {
		t.Fatalf("revoked = %+v", revoked)
	}
	if _, err := f.signIn(); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("revoked sign-in: %v", err)
	}
	names := f.eventNames()
	if len(names) != 3 || names[1] != EventRevoke || names[2] != EventSignInFail {
		t.Fatalf("events = %v", names)
	}
	list, err := f.svc.ListPasskeys(context.Background(), alice)
	if err != nil || len(list) != 1 || list[0].RevokedAt.IsZero() {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if f.counts.Failures("127.0.0.1").Count != 1 {
		t.Fatal("failed sign-in not counted for the rate limiter")
	}
}

func TestRevokeSomeoneElsesPasskeyIsNotFound(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	bob := f.account("bob", "human")
	pk, _ := f.register(alice, "Laptop")
	if err := f.svc.RevokePasskey(context.Background(), f.sessionFor(bob), pk.ID); contract.CodeOf(err) != contract.NotFound {
		t.Fatalf("other account: %v", err)
	}
	if err := f.svc.RevokePasskey(context.Background(), f.sessionFor(alice), 999); contract.CodeOf(err) != contract.NotFound {
		t.Fatalf("missing: %v", err)
	}
}

func TestSignCountMustIncrease(t *testing.T) {
	f := newFixture(t)
	f.register(f.account("alice", "human"), "Key")
	if _, err := f.signIn(); err != nil {
		t.Fatal(err)
	}
	f.authn.FrozenCounter = true
	if _, err := f.signIn(); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("replayed counter: %v", err)
	}
	evs := f.events()
	last := evs[len(evs)-1]
	if last.Event != EventSignInFail || !bytes.Contains(last.Details, []byte("sign count")) {
		t.Fatalf("last event = %+v", last)
	}
}

func TestCeremoniesAreSingleUseAndExpire(t *testing.T) {
	f := newFixture(t)
	f.register(f.account("alice", "human"), "Key")
	cer, _ := f.svc.BeginLogin(context.Background(), f.client)
	body, _ := f.authn.Assert(cer.Options)
	if _, err := f.svc.FinishLogin(context.Background(), cer.ID, body, f.client); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.FinishLogin(context.Background(), cer.ID, body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("second use: %v", err)
	}
	cer, _ = f.svc.BeginLogin(context.Background(), f.client)
	body, _ = f.authn.Assert(cer.Options)
	f.now = f.now.Add(CeremonyLifetime)
	if _, err := f.svc.FinishLogin(context.Background(), cer.ID, body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("expired: %v", err)
	}
	if _, err := f.svc.FinishLogin(context.Background(), "nope", body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("unknown: %v", err)
	}
}

func TestCeremonyKindMustMatch(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	cer, _ := f.svc.BeginRegistration(context.Background(), f.sessionFor(alice), f.client)
	if _, err := f.svc.FinishLogin(context.Background(), cer.ID, []byte(`{}`), f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("registration ceremony used for sign-in: %v", err)
	}
}

func TestWrongOriginIsRefused(t *testing.T) {
	f := newFixture(t)
	f.register(f.account("alice", "human"), "Key")
	f.authn.Origin = "http://evil.example:7744"
	if _, err := f.signIn(); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("foreign origin: %v", err)
	}
}

func TestUserVerificationIsRequired(t *testing.T) {
	f := newFixture(t)
	f.register(f.account("alice", "human"), "Key")
	f.authn.SkipUserVerify = true
	if _, err := f.signIn(); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Fatalf("without user verification: %v", err)
	}
}

func TestDisabledAccountCannotSignIn(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	f.register(alice, "Key")
	f.exec(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = ?`, alice)
	if _, err := f.signIn(); contract.CodeOf(err) != contract.AccountDisabled {
		t.Fatalf("disabled: %v", err)
	}
}

func TestDuplicateCredentialIsRefused(t *testing.T) {
	f := newFixture(t)
	_, cred := f.register(f.account("alice", "human"), "a")
	if err := f.svc.checkNewCredential(context.Background(), cred.ID); contract.CodeOf(err) != contract.Conflict {
		t.Fatalf("registered credential: %v", err)
	}
	if err := f.svc.checkNewCredential(context.Background(), []byte("new")); err != nil {
		t.Fatalf("new credential: %v", err)
	}
}

func TestPasskeyNameRules(t *testing.T) {
	cases := map[string]contract.Code{
		"":                                  contract.OK,
		"MacBook Touch ID":                  contract.OK,
		"bad\nname":                         contract.InvalidInput,
		strings.Repeat("y", MaxNameRunes):   contract.OK,
		strings.Repeat("y", MaxNameRunes+1): contract.TooLarge,
	}
	for name, want := range cases {
		_, err := passkeyName(name)
		if got := contract.CodeOf(err); got != want {
			t.Errorf("passkeyName(%q) = %v, want %v", name, got, want)
		}
	}
	if got, _ := passkeyName("   "); got != DefaultName {
		t.Fatalf("blank name = %q", got)
	}
}

func TestReauthRecordsLastReauthForStepUp(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	f.register(alice, "Key")
	in, err := f.signIn()
	if err != nil {
		t.Fatal(err)
	}
	p := auth.Principal{AccountID: alice, Kind: auth.KindHuman, Name: "alice", SessionID: in.Session.ID, Scope: auth.ScopeFull}

	steps := stepup.New(f.st)
	steps.Now = func() time.Time { return f.now }
	f.now = start.Add(time.Hour)
	tokenPrincipal := auth.Principal{AccountID: alice, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	id, _, err := steps.Request(context.Background(), tokenPrincipal, "board.create", map[string]string{"key": "GJ"}, "Create board GJ")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if err := steps.Approve(context.Background(), id, in.Session.ID); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("approve with a stale passkey check: %v", err)
	}

	cer, err := f.svc.BeginReauth(context.Background(), p, f.client)
	if err != nil {
		t.Fatalf("BeginReauth: %v", err)
	}
	body, err := f.authn.Assert(cer.Options)
	if err != nil {
		t.Fatal(err)
	}
	at, err := f.svc.Reauth(context.Background(), p, cer.ID, body, f.client)
	if err != nil {
		t.Fatalf("Reauth: %v", err)
	}
	if !at.Equal(f.now) {
		t.Fatalf("reauth at %v", at)
	}
	if err := steps.Approve(context.Background(), id, in.Session.ID); err != nil {
		t.Fatalf("approve after re-authentication: %v", err)
	}
}

func TestReauthNeedsTheSameSession(t *testing.T) {
	f := newFixture(t)
	alice := f.account("alice", "human")
	f.register(alice, "Key")
	in, _ := f.signIn()
	if _, err := f.svc.BeginReauth(context.Background(), auth.Principal{AccountID: alice, Kind: auth.KindHuman, TokenID: 4}, f.client); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("token principal: %v", err)
	}
	p := auth.Principal{AccountID: alice, Kind: auth.KindHuman, SessionID: in.Session.ID}
	cer, _ := f.svc.BeginReauth(context.Background(), p, f.client)
	body, _ := f.authn.Assert(cer.Options)
	other := auth.Principal{AccountID: alice, Kind: auth.KindHuman, SessionID: in.Session.ID + 1}
	if _, err := f.svc.Reauth(context.Background(), other, cer.ID, body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("other session: %v", err)
	}
}

func TestUserHandleRoundTrip(t *testing.T) {
	for _, id := range []int64{1, 42, 1 << 40} {
		got, ok := AccountFromHandle(UserHandle(id))
		if !ok || got != id {
			t.Errorf("handle of %d = %d, %v", id, got, ok)
		}
	}
	for _, bad := range [][]byte{nil, []byte("0"), []byte("007"), []byte("-1"), []byte("+5"), []byte("abc"), []byte("99999999999999999999")} {
		if _, ok := AccountFromHandle(bad); ok {
			t.Errorf("AccountFromHandle(%x) accepted", bad)
		}
	}
}

func TestCeremonyStoreIsBounded(t *testing.T) {
	c := newCeremonies()
	if c.limit != MaxCeremonies {
		t.Fatalf("limit = %d", c.limit)
	}
	c.limit = 3
	for i := range c.limit {
		if _, err := c.put(start, ceremony{kind: kindLogin, source: fmt.Sprintf("10.0.0.%d", i)}); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	if _, err := c.put(start, ceremony{kind: kindLogin, source: "10.0.1.1"}); !errors.Is(err, errBusy) {
		t.Fatalf("put beyond the limit: %v", err)
	}
	if _, err := c.put(start.Add(CeremonyLifetime), ceremony{kind: kindLogin, source: "10.0.1.1"}); err != nil {
		t.Fatalf("expired ceremonies were not pruned: %v", err)
	}
	if c.size() != 1 {
		t.Fatalf("size = %d", c.size())
	}
}

func (f *fixture) beginLogins(n int, c Client) []Ceremony {
	f.t.Helper()
	begun := make([]Ceremony, 0, n)
	for i := range n {
		cer, err := f.svc.BeginLogin(context.Background(), c)
		if err != nil {
			f.t.Fatalf("BeginLogin %d: %v", i+1, err)
		}
		begun = append(begun, cer)
	}
	return begun
}

func (f *fixture) wantSourceLimit(err error, wait time.Duration) {
	f.t.Helper()
	d, _ := errs.DetailsOf(err)
	if contract.CodeOf(err) != contract.RateLimited || d.RetryAfter != wait || errors.Is(err, errBusy) {
		f.t.Fatalf("got %v, want rate_limited for the source with a wait of %s", err, wait)
	}
}

func TestCeremoniesAreCappedPerSource(t *testing.T) {
	f := newFixture(t)
	other := Client{SourceIP: "192.0.2.7"}
	f.beginLogins(MaxCeremoniesPerSource, f.client)
	_, err := f.svc.BeginLogin(context.Background(), f.client)
	f.wantSourceLimit(err, CeremonyLifetime)
	f.beginLogins(MaxCeremoniesPerSource, other)
	_, err = f.svc.BeginLogin(context.Background(), other)
	f.wantSourceLimit(err, CeremonyLifetime)
	if f.svc.ceremonies.size() != 2*MaxCeremoniesPerSource {
		t.Fatalf("size = %d", f.svc.ceremonies.size())
	}
	if n := f.counts.Failures(f.client.SourceIP).Count; n != 0 {
		t.Fatalf("refused begins counted as %d failed authentications", n)
	}
}

func TestSourceCapCoversEveryCeremonyKind(t *testing.T) {
	f := newRecoverFixture(t)
	p := f.sessionFor(f.alice)
	begins := map[string]func() error{
		"register": func() error {
			_, err := f.svc.BeginRegistration(context.Background(), p, f.client)
			return err
		},
		"reauth": func() error {
			_, err := f.svc.BeginReauth(context.Background(), p, f.client)
			return err
		},
		"bootstrap": func() error {
			_, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "zion", "", f.client)
			return err
		},
		"join": func() error {
			_, err := f.begin(inviteCode, "")
			return err
		},
		"recovery": func() error {
			_, err := f.svc.BeginRecovery(context.Background(), f.code, true, f.client)
			return err
		},
	}
	f.beginLogins(MaxCeremoniesPerSource-len(begins), f.client)
	for name, begin := range begins {
		if err := begin(); err != nil {
			t.Fatalf("%s below the cap: %v", name, err)
		}
	}
	for _, begin := range begins {
		f.wantSourceLimit(begin(), CeremonyLifetime)
	}
	_, err := f.svc.BeginLogin(context.Background(), f.client)
	f.wantSourceLimit(err, CeremonyLifetime)
}

func TestFinishingACeremonyFreesItsSourceSlot(t *testing.T) {
	f := newFixture(t)
	f.register(f.account("alice", "human"), "Key")
	begun := f.beginLogins(MaxCeremoniesPerSource, f.client)
	body, err := f.authn.Assert(begun[0].Options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.FinishLogin(context.Background(), begun[0].ID, body, f.client); err != nil {
		t.Fatalf("FinishLogin at the cap: %v", err)
	}
	f.beginLogins(1, f.client)
	_, err = f.svc.BeginLogin(context.Background(), f.client)
	f.wantSourceLimit(err, CeremonyLifetime)
}

func TestExpiryFreesASourceSlot(t *testing.T) {
	f := newFixture(t)
	f.beginLogins(1, f.client)
	f.now = start.Add(time.Minute)
	f.beginLogins(MaxCeremoniesPerSource-1, f.client)
	_, err := f.svc.BeginLogin(context.Background(), f.client)
	f.wantSourceLimit(err, CeremonyLifetime-time.Minute)
	f.now = start.Add(CeremonyLifetime - time.Millisecond)
	_, err = f.svc.BeginLogin(context.Background(), f.client)
	f.wantSourceLimit(err, time.Second)
	f.now = start.Add(CeremonyLifetime)
	f.beginLogins(1, f.client)
	_, err = f.svc.BeginLogin(context.Background(), f.client)
	f.wantSourceLimit(err, time.Minute)
}

func TestNoOriginConfiguredFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.svc.Origins = nil
	if _, err := f.svc.BeginLogin(context.Background(), f.client); contract.CodeOf(err) != contract.Internal {
		t.Fatalf("unconfigured: %v", err)
	}
}

func TestStoredValuesAreBounded(t *testing.T) {
	if storedFlags(0x5d) != 0x5d || storedFlags(-1) != 0 || storedFlags(256) != 0 {
		t.Fatal("storedFlags")
	}
	if storedSignCount(7) != 7 || storedSignCount(-1) != math.MaxUint32 || storedSignCount(math.MaxUint32+1) != math.MaxUint32 {
		t.Fatal("storedSignCount")
	}
}

func TestRenamePasskey(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice := f.account("alice", "human")
	pk, _ := f.register(alice, "Laptop")
	p := f.sessionFor(alice)
	for range 2 {
		if err := f.svc.RenamePasskey(ctx, p, pk.ID, "  Work laptop ", f.client); err != nil {
			t.Fatalf("RenamePasskey: %v", err)
		}
	}
	if list, err := f.svc.ListPasskeys(ctx, alice); err != nil || len(list) != 1 || list[0].Name != "Work laptop" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	evs := f.events()
	if len(evs) != 2 || evs[1].Event != EventRename || evs[1].AccountID != alice || evs[1].SessionID != p.SessionID || evs[1].SourceIP != "127.0.0.1" ||
		!bytes.Contains(evs[1].Details, []byte(`"name":"Work laptop","old_name":"Laptop"`)) {
		t.Fatalf("events = %+v", evs)
	}
	if _, err := f.signIn(); err != nil {
		t.Fatalf("sign-in after the rename: %v", err)
	}
}

func TestRenamePasskeyRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.account("alice", "human"), f.account("bob", "human")
	pk, _ := f.register(alice, "Laptop")
	revoked, _ := f.register(alice, "Old phone")
	p := f.sessionFor(alice)
	if err := f.svc.RevokePasskey(ctx, p, revoked.ID); err != nil {
		t.Fatal(err)
	}
	before := len(f.events())
	for name, c := range map[string]struct {
		p    auth.Principal
		id   int64
		name string
		want contract.Code
	}{
		"token only":        {auth.Principal{AccountID: alice, Kind: auth.KindHuman, TokenID: 3, Scope: auth.ScopeFull}, pk.ID, "x", contract.Forbidden},
		"another account's": {f.sessionFor(bob), pk.ID, "x", contract.NotFound},
		"unknown":           {p, 999, "x", contract.NotFound},
		"revoked":           {p, revoked.ID, "x", contract.NotFound},
		"empty name":        {p, pk.ID, "  ", contract.InvalidInput},
		"control character": {p, pk.ID, "a\nb", contract.InvalidInput},
		"too long":          {p, pk.ID, strings.Repeat("x", MaxNameRunes+1), contract.TooLarge},
	} {
		if err := f.svc.RenamePasskey(ctx, c.p, c.id, c.name, f.client); contract.CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	if list, _ := f.svc.ListPasskeys(ctx, alice); list[0].Name != "Laptop" || list[1].Name != "Old phone" {
		t.Errorf("list = %+v", list)
	}
	if got := len(f.events()); got != before {
		t.Errorf("%d events after refused renames, want %d", got, before)
	}
}
