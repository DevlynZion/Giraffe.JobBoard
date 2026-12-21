package passkey

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const bootstrapCode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

type bootstrapFixture struct {
	*fixture
	used int
}

func newBootstrapFixture(t *testing.T) *bootstrapFixture {
	t.Helper()
	f := &bootstrapFixture{fixture: newFixture(t)}
	hash := sha256.Sum256([]byte(bootstrapCode))
	f.exec(`UPDATE instance SET bootstrap_code_hash = ? WHERE id = 1`, hash[:])
	f.svc.Pipeline = write.New(f.st, func() time.Time { return f.now })
	f.svc.BootstrapUsed = func() { f.used++ }
	return f
}

func (f *bootstrapFixture) join(authn *passkeytest.Authenticator, code, name string) (SignIn, error) {
	f.t.Helper()
	cer, err := f.svc.BeginBootstrap(context.Background(), code, name, "", f.client)
	if err != nil {
		return SignIn{}, err
	}
	body, _, err := authn.Register(cer.Options)
	if err != nil {
		f.t.Fatalf("authenticator register: %v", err)
	}
	return f.svc.FinishBootstrap(context.Background(), cer.ID, "Laptop", body, f.client)
}

func (f *bootstrapFixture) codeState() ([]byte, sql.NullInt64) {
	f.t.Helper()
	var hash []byte
	var usedAt sql.NullInt64
	if err := f.st.Task.Writer.QueryRow(`SELECT bootstrap_code_hash, bootstrap_used_at FROM instance WHERE id = 1`).Scan(&hash, &usedAt); err != nil {
		f.t.Fatal(err)
	}
	return hash, usedAt
}

func (f *bootstrapFixture) humans() int {
	f.t.Helper()
	var n int
	if err := f.st.Task.Writer.QueryRow(`SELECT count(*) FROM account WHERE kind = 'human'`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

type lockedOut struct{}

func (lockedOut) CheckSource(string) error {
	return errs.With(errs.ErrRateLimited, errs.Details{RetryAfter: time.Minute, Reason: "locked out"})
}

func TestBootstrapCreatesTheFirstAdministratorWithASession(t *testing.T) {
	f := newBootstrapFixture(t)
	cer, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "zion", "Zion N", f.client)
	if err != nil {
		t.Fatalf("BeginBootstrap: %v", err)
	}
	body, _, err := f.authn.Register(cer.Options)
	if err != nil {
		t.Fatal(err)
	}
	in, err := f.svc.FinishBootstrap(context.Background(), cer.ID, "Laptop", body, f.client)
	if err != nil {
		t.Fatalf("FinishBootstrap: %v", err)
	}
	if in.AccountName != "zion" || in.PasskeyID == 0 || in.Session.Value == "" || in.Session.CSRFToken == "" {
		t.Fatalf("sign-in = %+v", in)
	}

	var kind, display string
	var invited sql.NullInt64
	if err := f.st.Task.Writer.QueryRow(`SELECT kind, display_name, invited_via FROM account WHERE id = ?`, in.Session.AccountID).Scan(&kind, &display, &invited); err != nil {
		t.Fatal(err)
	}
	if kind != "human" || display != "Zion N" || invited.Valid {
		t.Fatalf("account kind %q display %q invited %v", kind, display, invited)
	}
	if list, _ := f.svc.ListPasskeys(context.Background(), in.Session.AccountID); len(list) != 1 || list[0].Name != "Laptop" {
		t.Fatalf("passkeys = %+v", list)
	}
	p, err := f.sessions.Authenticate(context.Background(), session.Presented{Value: in.Session.Value})
	if err != nil || p.AccountID != in.Session.AccountID || p.SessionID != in.Session.ID || p.Kind != auth.KindHuman {
		t.Fatalf("session principal %+v, %v", p, err)
	}
	hash, usedAt := f.codeState()
	if hash != nil || usedAt.Int64 != f.now.UnixMilli() {
		t.Fatalf("bootstrap code hash %x used_at %v", hash, usedAt)
	}
	if f.used != 1 {
		t.Fatalf("BootstrapUsed called %d times", f.used)
	}
	evs := f.events()
	if len(evs) != 2 || evs[0].Event != EventBootstrapUse || evs[1].Event != EventAdd {
		t.Fatalf("events = %v", f.eventNames())
	}
	if evs[0].AccountID != in.Session.AccountID || evs[0].AccountName != "zion" || evs[0].SourceIP != "127.0.0.1" {
		t.Fatalf("bootstrap.use = %+v", evs[0])
	}

	f.now = start.Add(time.Minute)
	again, err := f.signIn()
	if err != nil || again.Session.AccountID != in.Session.AccountID {
		t.Fatalf("sign in with the bootstrap passkey: %+v, %v", again, err)
	}
}

func TestBootstrapCodeWorksOnlyOnce(t *testing.T) {
	f := newBootstrapFixture(t)
	if _, err := f.join(f.authn, bootstrapCode, "zion"); err != nil {
		t.Fatalf("first use: %v", err)
	}
	_, err := f.join(passkeytest.New(LocalOrigin(port)), bootstrapCode, "mallory")
	if contract.CodeOf(err) != contract.Forbidden || !errors.Is(err, errBootstrapUsed) {
		t.Fatalf("second use: %v", err)
	}
	if f.humans() != 1 || f.used != 1 {
		t.Fatalf("humans %d, used %d", f.humans(), f.used)
	}
	if f.counts.Failures("127.0.0.1").Count != 1 {
		t.Fatalf("failures = %+v", f.counts.Failures("127.0.0.1"))
	}
	if names := f.eventNames(); names[len(names)-1] != EventBootstrapFail {
		t.Fatalf("events = %v", names)
	}
}

func TestWrongBootstrapCodeCountsAsAFailedAuthentication(t *testing.T) {
	f := newBootstrapFixture(t)
	for _, code := range []string{"WRONGWRONGWRONGWRONGWRONGW", "", bootstrapCode + "X"} {
		_, err := f.svc.BeginBootstrap(context.Background(), code, "zion", "", f.client)
		if contract.CodeOf(err) != contract.Forbidden || !errors.Is(err, errBootstrapWrong) {
			t.Fatalf("code %q: %v", code, err)
		}
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 3 {
		t.Fatalf("failures = %d", got)
	}
	evs := f.events()
	if len(evs) != 3 || evs[0].Event != EventBootstrapFail || evs[0].AccountName != "" {
		t.Fatalf("events = %+v", evs)
	}
	if hash, _ := f.codeState(); hash == nil {
		t.Fatal("a wrong code used up the bootstrap code")
	}
	if f.humans() != 0 || f.used != 0 {
		t.Fatalf("humans %d, used %d", f.humans(), f.used)
	}
}

func TestWrongBootstrapCodeIsRateLimitedWhileLockedOut(t *testing.T) {
	f := newBootstrapFixture(t)
	f.svc.Lockout = lockedOut{}
	_, err := f.svc.BeginBootstrap(context.Background(), "WRONG", "zion", "", f.client)
	if contract.CodeOf(err) != contract.RateLimited {
		t.Fatalf("wrong code while locked out: %v", err)
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 0 {
		t.Fatalf("failures recorded while locked out = %d", got)
	}
	if _, err := f.join(f.authn, bootstrapCode, "zion"); err != nil {
		t.Fatalf("the right code while locked out: %v", err)
	}
}

func TestBootstrapCodeUsedDuringTheCeremonyIsRefused(t *testing.T) {
	f := newBootstrapFixture(t)
	first, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "zion", "", f.client)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "other", "", f.client)
	if err != nil {
		t.Fatal(err)
	}
	other := passkeytest.New(LocalOrigin(port))
	body1, _, _ := f.authn.Register(first.Options)
	body2, _, _ := other.Register(second.Options)
	if _, err := f.svc.FinishBootstrap(context.Background(), first.ID, "", body1, f.client); err != nil {
		t.Fatalf("first finish: %v", err)
	}
	if _, err := f.svc.FinishBootstrap(context.Background(), second.ID, "", body2, f.client); !errors.Is(err, errBootstrapUsed) {
		t.Fatalf("second finish: %v", err)
	}
	if f.humans() != 1 {
		t.Fatalf("humans = %d", f.humans())
	}
}

func TestBootstrapNameRules(t *testing.T) {
	f := newBootstrapFixture(t)
	f.account("claude", "agent")
	for _, name := range []string{"", "-bad", "claude", "CLAUDE"} {
		if _, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, name, "", f.client); contract.CodeOf(err) != contract.InvalidInput {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	if f.counts.Failures("127.0.0.1").Count != 0 {
		t.Fatal("a bad name with the right code counted as a failed authentication")
	}
}

func TestBootstrapFinishRollsBackWhenAnotherAccountTookTheID(t *testing.T) {
	f := newBootstrapFixture(t)
	cer, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "zion", "", f.client)
	if err != nil {
		t.Fatal(err)
	}
	f.account("claude", "agent")
	body, _, _ := f.authn.Register(cer.Options)
	if _, err := f.svc.FinishBootstrap(context.Background(), cer.ID, "", body, f.client); contract.CodeOf(err) != contract.Conflict {
		t.Fatalf("finish: %v", err)
	}
	if hash, _ := f.codeState(); hash == nil {
		t.Fatal("the code was used up by a failed bootstrap")
	}
	if f.humans() != 0 || f.used != 0 {
		t.Fatalf("humans %d, used %d", f.humans(), f.used)
	}
	if names := f.eventNames(); !slices.Equal(names, []string{EventBootstrapUse, EventAdd, EventBootstrapFail}) {
		t.Fatalf("events = %v", names)
	}
	if _, err := f.join(passkeytest.New(LocalOrigin(port)), bootstrapCode, "zion"); err != nil {
		t.Fatalf("starting again: %v", err)
	}
}

func TestBootstrapCeremonyCannotBeFinishedAsARegistration(t *testing.T) {
	f := newBootstrapFixture(t)
	cer, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "zion", "", f.client)
	if err != nil {
		t.Fatal(err)
	}
	other := f.account("alice", "human")
	body, _, _ := f.authn.Register(cer.Options)
	if _, err := f.svc.FinishRegistration(context.Background(), f.sessionFor(other), cer.ID, "", body, f.client); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("finish as registration: %v", err)
	}
	if _, err := f.svc.FinishBootstrap(context.Background(), cer.ID, "", body, f.client); !errors.Is(err, errNoCeremony) {
		t.Fatalf("ceremony should be spent: %v", err)
	}
}

func TestBootstrapWithoutAPipelineFailsClosed(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.BeginBootstrap(context.Background(), bootstrapCode, "zion", "", f.client); !errors.Is(err, errNoBootstrapWriter) {
		t.Fatalf("begin: %v", err)
	}
}

func TestBootstrapCodeIsTrimmedBeforeTheChecks(t *testing.T) {
	f := newBootstrapFixture(t)
	if _, err := f.svc.BeginBootstrap(context.Background(), "   ", "zion", "", f.client); !errors.Is(err, errBootstrapWrong) {
		t.Fatalf("blank code: %v", err)
	}
	if _, err := f.join(f.authn, "  "+bootstrapCode+"\n", "zion"); err != nil {
		t.Fatalf("code with surrounding space: %v", err)
	}
}
