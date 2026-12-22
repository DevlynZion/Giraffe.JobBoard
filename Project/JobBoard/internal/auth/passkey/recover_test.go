package passkey

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type recoverFixture struct {
	*joinFixture
	alice  int64
	code   string
	old    []*passkeytest.Credential
	fresh  *passkeytest.Authenticator
	before int
}

func newRecoverFixture(t *testing.T) *recoverFixture {
	t.Helper()
	f := &recoverFixture{joinFixture: newJoinFixture(t), alice: 1, fresh: passkeytest.New(LocalOrigin(port))}
	for _, name := range []string{"Laptop", "Phone"} {
		_, cred := f.register(f.alice, name)
		f.old = append(f.old, cred)
	}
	issued, err := recovery.New(f.st, f.svc.Pipeline, nil).IssueOnHost(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	f.code = issued.Code
	f.before = len(f.events())
	return f
}

func (f *recoverFixture) mustBeginRecovery(revokeOld bool) Ceremony {
	f.t.Helper()
	cer, err := f.svc.BeginRecovery(context.Background(), f.code, revokeOld, f.client)
	if err != nil {
		f.t.Fatalf("BeginRecovery: %v", err)
	}
	return cer
}

func (f *recoverFixture) finishRecovery(cer Ceremony, authn *passkeytest.Authenticator) (SignIn, error) {
	f.t.Helper()
	body, _, err := authn.Register(cer.Options)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.svc.FinishRecovery(context.Background(), cer.ID, "New laptop", body, f.client)
}

func (f *recoverFixture) live() []string {
	f.t.Helper()
	list, err := f.svc.ListPasskeys(context.Background(), f.alice)
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, p := range list {
		if p.RevokedAt.IsZero() {
			names = append(names, p.Name)
		}
	}
	return names
}

func (f *recoverFixture) newEvents() []string {
	f.t.Helper()
	return f.eventNames()[f.before:]
}

func TestRecoveryRegistersAPasskeyRevokesTheOldOnesAndSignsIn(t *testing.T) {
	f := newRecoverFixture(t)
	f.code = " " + f.code + "\n"
	in, err := f.finishRecovery(f.mustBeginRecovery(true), f.fresh)
	if err != nil {
		t.Fatalf("FinishRecovery: %v", err)
	}
	if in.AccountName != "alice" || in.Session.AccountID != f.alice || in.Session.CSRFToken == "" {
		t.Fatalf("sign-in = %+v", in)
	}
	if p, err := f.sessions.Authenticate(context.Background(), session.Presented{Value: in.Session.Value}); err != nil || p.AccountID != f.alice {
		t.Fatalf("session principal %+v, %v", p, err)
	}
	if f.humans() != 1 {
		t.Errorf("humans = %d", f.humans())
	}
	if live := f.live(); !slices.Equal(live, []string{"New laptop"}) {
		t.Errorf("live passkeys = %v", live)
	}
	if n := f.count(`SELECT count(*) FROM passkey WHERE revoked_by = ? AND revoked_at = ?`, f.alice, f.now.UnixMilli()); n != 2 {
		t.Errorf("revoked passkeys = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE action = ? AND actor_id = ?`, recovery.EventUse, f.alice); n != 1 {
		t.Errorf("activity entries = %d", n)
	}
	if evs := f.newEvents(); !slices.Equal(evs, []string{recovery.EventUse, EventRevoke, EventRevoke, EventAdd}) {
		t.Fatalf("events = %v", evs)
	}
	ev := f.events()[f.before]
	if ev.AccountID != f.alice || ev.AccountName != "alice" || ev.SessionID != in.Session.ID || ev.SourceIP != "127.0.0.1" || strings.Contains(string(ev.Details), strings.TrimSpace(f.code)) {
		t.Errorf("recovery.use = %+v", ev)
	}
	want := map[store.CredentialKind][][]byte{
		store.CredentialInvitation: {recovery.Hash(strings.TrimSpace(f.code))},
		store.CredentialPasskey:    {f.old[0].ID, f.old[1].ID},
	}
	revoked := f.revoked()
	if len(revoked) != 3 {
		t.Errorf("revoked = %+v", revoked)
	}
	for _, r := range revoked {
		if !slices.ContainsFunc(want[r.Kind], func(ref []byte) bool { return bytes.Equal(ref, r.Ref) }) {
			t.Errorf("unexpected revoked credential %+v", r)
		}
	}

	f.now = start.Add(time.Minute)
	if _, err := f.signIn(); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Errorf("sign in with an old passkey: %v", err)
	}
	f.authn = f.fresh
	if again, err := f.signIn(); err != nil || again.Session.AccountID != f.alice {
		t.Errorf("sign in with the new passkey: %+v, %v", again, err)
	}
}

func TestRecoveryCanKeepTheOldPasskeys(t *testing.T) {
	f := newRecoverFixture(t)
	if _, err := f.finishRecovery(f.mustBeginRecovery(false), f.fresh); err != nil {
		t.Fatal(err)
	}
	if live := f.live(); !slices.Equal(live, []string{"Laptop", "Phone", "New laptop"}) {
		t.Errorf("live passkeys = %v", live)
	}
	if evs := f.newEvents(); !slices.Equal(evs, []string{recovery.EventUse, EventAdd}) {
		t.Errorf("events = %v", evs)
	}
	f.now = start.Add(time.Minute)
	if _, err := f.signIn(); err != nil {
		t.Errorf("sign in with a kept passkey: %v", err)
	}
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	f := newRecoverFixture(t)
	first, second := f.mustBeginRecovery(true), f.mustBeginRecovery(true)
	if _, err := f.finishRecovery(first, f.fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finishRecovery(second, passkeytest.New(LocalOrigin(port))); contract.CodeOf(err) != contract.Forbidden || !recovery.Refused(err) {
		t.Fatalf("second finish: %v", err)
	}
	if _, err := f.svc.BeginRecovery(context.Background(), f.code, true, f.client); contract.CodeOf(err) != contract.Forbidden || !recovery.Refused(err) {
		t.Fatalf("begin after use: %v", err)
	}
	if live := f.live(); !slices.Equal(live, []string{"New laptop"}) {
		t.Errorf("live passkeys = %v", live)
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 2 {
		t.Errorf("failures = %d, want 2", got)
	}
	if evs := f.newEvents(); !slices.Equal(evs[len(evs)-2:], []string{recovery.EventFail, recovery.EventFail}) {
		t.Errorf("events = %v", evs)
	}
}

func TestExpiredRecoveryCodeIsRefusedAtFinish(t *testing.T) {
	f := newRecoverFixture(t)
	f.now = start.Add(recovery.Lifetime - time.Minute)
	cer := f.mustBeginRecovery(true)
	f.now = start.Add(recovery.Lifetime)
	if _, err := f.finishRecovery(cer, f.fresh); !recovery.Refused(err) {
		t.Fatalf("finish: %v", err)
	}
	if live := f.live(); len(live) != 2 {
		t.Errorf("live passkeys = %v", live)
	}
}

func TestWrongRecoveryCodeCountsAndIsRateLimitedWhileLockedOut(t *testing.T) {
	f := newRecoverFixture(t)
	for _, code := range []string{"", "WRONG", inviteCode, bootstrapCode} {
		if _, err := f.svc.BeginRecovery(context.Background(), code, true, f.client); contract.CodeOf(err) != contract.Forbidden {
			t.Fatalf("code %q: %v", code, err)
		}
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 4 {
		t.Fatalf("failures = %d", got)
	}
	f.svc.Lockout = lockedOut{}
	if _, err := f.svc.BeginRecovery(context.Background(), "WRONG", true, f.client); contract.CodeOf(err) != contract.RateLimited {
		t.Fatalf("wrong code while locked out: %v", err)
	}
	if _, err := f.finishRecovery(f.mustBeginRecovery(true), f.fresh); err != nil {
		t.Fatalf("the right code while locked out: %v", err)
	}
}

func TestDisabledAccountCannotRecover(t *testing.T) {
	f := newRecoverFixture(t)
	cer := f.mustBeginRecovery(true)
	f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.alice)
	if _, err := f.finishRecovery(cer, f.fresh); contract.CodeOf(err) != contract.AccountDisabled {
		t.Errorf("finish: %v", err)
	}
	if _, err := f.svc.BeginRecovery(context.Background(), f.code, true, f.client); contract.CodeOf(err) != contract.AccountDisabled {
		t.Errorf("begin: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM invitation WHERE kind = 'recovery' AND used_at IS NOT NULL`); n != 0 || len(f.live()) != 2 || len(f.revoked()) != 0 {
		t.Error("a refused recovery changed the account")
	}
}

func TestRecoveryRollsBackWhenTheSecurityStoreFails(t *testing.T) {
	f := newRecoverFixture(t)
	cer := f.mustBeginRecovery(true)
	if _, err := f.st.Security.Writer.Exec(`DROP TABLE revoked_credential`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finishRecovery(cer, f.fresh); err == nil {
		t.Fatal("recovered without a security record")
	}
	if live := f.live(); !slices.Equal(live, []string{"Laptop", "Phone"}) || f.count(`SELECT count(*) FROM invitation WHERE used_at IS NOT NULL`) != 0 {
		t.Fatalf("the task store changed before the security store: %v", live)
	}
}

func TestRecoveryAndJoinDoNotMix(t *testing.T) {
	f := newRecoverFixture(t)
	if _, err := f.svc.FinishJoin(context.Background(), f.mustBeginRecovery(true).ID, "", nil, f.client); !errors.Is(err, errNoCeremony) {
		t.Errorf("finish a recovery as a join: %v", err)
	}
	if _, err := f.svc.FinishRecovery(context.Background(), f.mustBegin(inviteCode, "bob").ID, "", nil, f.client); !errors.Is(err, errNoCeremony) {
		t.Errorf("finish a join as a recovery: %v", err)
	}
	if _, err := f.begin(f.code, "bob"); !invite.Refused(err) {
		t.Errorf("join with a recovery code: %v", err)
	}
}

func TestRecoveryWithoutAPipelineFailsClosed(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.BeginRecovery(context.Background(), "x", true, f.client); !errors.Is(err, errNoJoiningWriter) {
		t.Errorf("begin: %v", err)
	}
	if _, err := f.svc.FinishRecovery(context.Background(), "x", "", nil, f.client); !errors.Is(err, errNoJoiningWriter) {
		t.Errorf("finish: %v", err)
	}
}
