package passkey

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const inviteCode = "INVITEINVITEINVITEINVITEIN"

type joinFixture struct {
	*bootstrapFixture
}

func newJoinFixture(t *testing.T) *joinFixture {
	t.Helper()
	f := &joinFixture{newBootstrapFixture(t)}
	f.account("alice", "human")
	f.addInvitation(inviteCode, "bob")
	return f
}

func (f *joinFixture) addInvitation(code, name string) {
	f.t.Helper()
	f.exec(`INSERT INTO invitation (kind, code_hash, suggested_name, created_at, created_by, expires_at) VALUES ('invite', ?, ?, ?, 1, ?)`,
		invite.Hash(code), name, f.now.UnixMilli(), f.now.Add(invite.Lifetime).UnixMilli())
}

func (f *joinFixture) begin(code, name string) (Ceremony, error) {
	return f.svc.BeginJoin(context.Background(), code, name, "", f.client)
}

func (f *joinFixture) finish(cer Ceremony, authn *passkeytest.Authenticator) (SignIn, error) {
	f.t.Helper()
	body, _, err := authn.Register(cer.Options)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.svc.FinishJoin(context.Background(), cer.ID, "Laptop", body, f.client)
}

func (f *joinFixture) mustBegin(code, name string) Ceremony {
	f.t.Helper()
	cer, err := f.begin(code, name)
	if err != nil {
		f.t.Fatalf("BeginJoin: %v", err)
	}
	return cer
}

func (f *joinFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *joinFixture) revoked() []store.RevokedCredential {
	f.t.Helper()
	var out []store.RevokedCredential
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		out, err = sec.RevokedCredentials(context.Background())
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestJoinCreatesAHumanOnEveryBoardWithAPasskeyAndASession(t *testing.T) {
	f := newJoinFixture(t)
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'One', 1, 1), (2, 'XY', 'Two', 1, 1)`)
	cer, err := f.svc.BeginJoin(context.Background(), " "+inviteCode+"\n", "robert", "Robert B", f.client)
	if err != nil {
		t.Fatal(err)
	}
	in, err := f.finish(cer, f.authn)
	if err != nil {
		t.Fatalf("FinishJoin: %v", err)
	}
	id := in.Session.AccountID
	if in.AccountName != "robert" || in.PasskeyID == 0 || in.Session.CSRFToken == "" {
		t.Fatalf("sign-in = %+v", in)
	}
	if n := f.count(`SELECT count(*) FROM account WHERE id = ? AND kind = 'human' AND display_name = 'Robert B' AND invited_via = 1`, id); n != 1 {
		t.Error("account row is wrong")
	}
	if n := f.count(`SELECT count(*) FROM board_member WHERE account_id = ?`, id); n != 2 {
		t.Errorf("member of %d boards, want 2", n)
	}
	if n := f.count(`SELECT count(*) FROM invitation WHERE id = 1 AND used_by_account_id = ? AND used_at = ?`, id, f.now.UnixMilli()); n != 1 {
		t.Error("the invitation is not marked used")
	}
	p, err := f.sessions.Authenticate(context.Background(), session.Presented{Value: in.Session.Value})
	if err != nil || p.AccountID != id || p.Kind != auth.KindHuman {
		t.Fatalf("session principal %+v, %v", p, err)
	}
	if names := f.eventNames(); !slices.Equal(names, []string{invite.EventUse, EventAdd}) {
		t.Fatalf("events = %v", names)
	}
	if ev := f.events()[0]; ev.AccountID != id || ev.AccountName != "robert" || ev.SessionID != in.Session.ID || ev.SourceIP != "127.0.0.1" || strings.Contains(string(ev.Details), inviteCode) {
		t.Errorf("invite.use = %+v", ev)
	}
	if r := f.revoked(); len(r) != 1 || r[0].Kind != store.CredentialInvitation || !bytes.Equal(r[0].Ref, invite.Hash(inviteCode)) {
		t.Errorf("revoked = %+v", r)
	}

	f.now = start.Add(time.Minute)
	again, err := f.signIn()
	if err != nil || again.Session.AccountID != id {
		t.Fatalf("sign in with the joining passkey: %+v, %v", again, err)
	}
}

func TestJoinUsesTheSuggestedNameWhenNoneIsGiven(t *testing.T) {
	f := newJoinFixture(t)
	in, err := f.finish(f.mustBegin(inviteCode, ""), f.authn)
	if err != nil || in.AccountName != "bob" {
		t.Fatalf("joined as %q, %v", in.AccountName, err)
	}
	f.exec(`INSERT INTO invitation (kind, code_hash, created_at, expires_at) VALUES ('invite', ?, 1, ?)`, invite.Hash("NONAME"), f.now.Add(time.Hour).UnixMilli())
	if _, err := f.begin("NONAME", ""); contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("no name at all: %v", err)
	}
}

func TestInvitationWorksOnce(t *testing.T) {
	f := newJoinFixture(t)
	first, second := f.mustBegin(inviteCode, "bob"), f.mustBegin(inviteCode, "mallory")
	if _, err := f.finish(first, f.authn); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(second, passkeytest.New(LocalOrigin(port))); contract.CodeOf(err) != contract.Forbidden || !invite.Refused(err) {
		t.Fatalf("second finish: %v", err)
	}
	if _, err := f.begin(inviteCode, "mallory"); contract.CodeOf(err) != contract.Forbidden {
		t.Fatalf("begin after use: %v", err)
	}
	if f.humans() != 2 {
		t.Fatalf("humans = %d, want alice and bob", f.humans())
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 2 {
		t.Errorf("failures = %d, want 2", got)
	}
	names := f.eventNames()
	if !slices.Equal(names[2:], []string{invite.EventFail, invite.EventFail}) {
		t.Errorf("events = %v", names)
	}
}

func TestExpiredOrRevokedInvitationIsRefused(t *testing.T) {
	for name, change := range map[string]func(f *joinFixture){
		"expired": func(f *joinFixture) { f.exec(`UPDATE invitation SET expires_at = ?`, f.now.UnixMilli()) },
		"revoked": func(f *joinFixture) { f.exec(`UPDATE invitation SET revoked_at = ?`, f.now.UnixMilli()) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newJoinFixture(t)
			cer := f.mustBegin(inviteCode, "bob")
			change(f)
			if _, err := f.finish(cer, f.authn); contract.CodeOf(err) != contract.Forbidden || !invite.Refused(err) {
				t.Errorf("finish: %v", err)
			}
			if _, err := f.begin(inviteCode, "bob"); contract.CodeOf(err) != contract.Forbidden || !invite.Refused(err) {
				t.Errorf("begin: %v", err)
			}
			if f.humans() != 1 || len(f.revoked()) != 0 {
				t.Errorf("humans %d, revoked %v", f.humans(), f.revoked())
			}
		})
	}
}

func TestWrongInvitationCodeCountsAndIsRateLimitedWhileLockedOut(t *testing.T) {
	f := newJoinFixture(t)
	for _, code := range []string{"", "WRONG", bootstrapCode} {
		if _, err := f.begin(code, "bob"); contract.CodeOf(err) != contract.Forbidden {
			t.Fatalf("code %q: %v", code, err)
		}
	}
	if got := f.counts.Failures("127.0.0.1").Count; got != 3 {
		t.Fatalf("failures = %d", got)
	}
	f.svc.Lockout = lockedOut{}
	if _, err := f.begin("WRONG", "bob"); contract.CodeOf(err) != contract.RateLimited {
		t.Fatalf("wrong code while locked out: %v", err)
	}
	if _, err := f.finish(f.mustBegin(inviteCode, "bob"), f.authn); err != nil {
		t.Fatalf("the right code while locked out: %v", err)
	}
}

func TestJoinNameRules(t *testing.T) {
	f := newJoinFixture(t)
	f.exec(`UPDATE account SET name_skeleton = ? WHERE id = 1`, names.Skeleton("alice"))
	for _, name := range []string{"-bad", "alice", "ALICE", "\u0430lice"} {
		if _, err := f.begin(inviteCode, name); contract.CodeOf(err) != contract.InvalidInput {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if f.counts.Failures("127.0.0.1").Count != 0 {
		t.Error("a bad name with the right code counted as a failed authentication")
	}
}

func TestFailedJoinLeavesTheInvitationUsable(t *testing.T) {
	f := newJoinFixture(t)
	cer := f.mustBegin(inviteCode, "bob")
	f.account("claude", "agent")
	if _, err := f.finish(cer, f.authn); contract.CodeOf(err) != contract.Conflict {
		t.Fatalf("finish after another account was created: %v", err)
	}
	if f.humans() != 1 || len(f.revoked()) != 0 || len(f.events()) != 0 {
		t.Fatalf("humans %d, revoked %v, events %v", f.humans(), f.revoked(), f.eventNames())
	}
	if _, err := f.finish(f.mustBegin(inviteCode, "bob"), f.authn); err != nil {
		t.Fatalf("starting again: %v", err)
	}
}

func TestJoinRollsBackWhenTheSecurityStoreFails(t *testing.T) {
	f := newJoinFixture(t)
	cer := f.mustBegin(inviteCode, "bob")
	if _, err := f.st.Security.Writer.Exec(`DROP TABLE revoked_credential`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(cer, f.authn); err == nil {
		t.Fatal("joined without a security record")
	}
	if f.humans() != 1 || f.count(`SELECT count(*) FROM invitation WHERE used_at IS NOT NULL`) != 0 {
		t.Fatal("the task store changed before the security store")
	}
}

func TestJoinAndBootstrapCeremoniesDoNotMix(t *testing.T) {
	f := newJoinFixture(t)
	cer := f.mustBegin(inviteCode, "bob")
	if _, err := f.svc.FinishBootstrap(context.Background(), cer.ID, "", json.RawMessage(`{}`), f.client); !errors.Is(err, errNoCeremony) {
		t.Fatalf("finish as bootstrap: %v", err)
	}
	if hash, _ := f.codeState(); hash == nil {
		t.Fatal("an invitation used up the bootstrap code")
	}
}

func TestJoinWithoutAPipelineFailsClosed(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.BeginJoin(context.Background(), inviteCode, "bob", "", f.client); !errors.Is(err, errNoJoiningWriter) {
		t.Fatalf("begin: %v", err)
	}
	if _, err := f.svc.FinishJoin(context.Background(), "x", "", nil, f.client); !errors.Is(err, errNoJoiningWriter) {
		t.Fatalf("finish: %v", err)
	}
}
