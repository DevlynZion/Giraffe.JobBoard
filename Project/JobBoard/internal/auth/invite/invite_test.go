package invite

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type fixture struct {
	t        *testing.T
	st       *store.Store
	svc      *Service
	stepUps  *stepup.Service
	pipeline *write.Pipeline
	now      time.Time
	alice    auth.Principal
	robot    auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{
		t:     t,
		st:    st,
		now:   time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
		alice: auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull},
		robot: auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull},
	}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1)`)
	clock := func() time.Time { return f.now }
	f.pipeline = write.New(st, clock)
	f.stepUps = stepup.New(st)
	f.stepUps.Now = clock
	f.svc = New(st, f.pipeline, f.stepUps)
	f.svc.Now = clock
	f.svc.BaseURL = "http://localhost:7744"
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) actor(stepUpID string) Actor {
	return Actor{Principal: f.alice, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: "127.0.0.1"}
}

func (f *fixture) approve(err error) string {
	f.t.Helper()
	d, _ := errs.DetailsOf(err)
	if !errors.Is(err, errs.ErrStepUpRequired) || d.StepUpID == "" {
		f.t.Fatalf("want step_up_required, got %v", err)
	}
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 1, ?, ?, ?)`,
		f.now.UnixMilli(), f.now.Add(time.Hour).UnixMilli(), f.now.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, session); err != nil {
		f.t.Fatal(err)
	}
	return d.StepUpID
}

func (f *fixture) invite(name string) Issued {
	f.t.Helper()
	_, err := f.svc.Create(context.Background(), f.actor(""), name)
	issued, err := f.svc.Create(context.Background(), f.actor(f.approve(err)), name)
	if err != nil {
		f.t.Fatalf("Create: %v", err)
	}
	return issued
}

func (f *fixture) revoke(id int64) (Invitation, error) {
	f.t.Helper()
	_, err := f.svc.Revoke(context.Background(), f.actor(""), id)
	return f.svc.Revoke(context.Background(), f.actor(f.approve(err)), id)
}

func (f *fixture) open(code string) error {
	f.t.Helper()
	return f.st.ReadTx(context.Background(), func(q *store.Queries) error {
		_, err := Open(context.Background(), q, Hash(code), f.now)
		return err
	})
}

func (f *fixture) use(id int64) error {
	f.t.Helper()
	_, err := f.pipeline.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		return write.Result{}, Use(w, id, f.alice.AccountID, f.now)
	})
	return err
}

func (f *fixture) security() (events []store.SecurityEvent, revoked []store.RevokedCredential) {
	f.t.Helper()
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		if err != nil {
			return err
		}
		for _, ev := range all {
			if strings.HasPrefix(ev.Event, "invite.") {
				events = append(events, ev)
			}
		}
		revoked, err = sec.RevokedCredentials(context.Background())
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return events, revoked
}

func TestCreateNeedsStepUpThenShowsTheCodeOnce(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(context.Background(), f.actor(""), " bob ")
	id := f.approve(err)
	if n := f.count(`SELECT count(*) FROM invitation`); n != 0 {
		t.Fatalf("%d invitations before the step-up was used", n)
	}
	issued, err := f.svc.Create(context.Background(), f.actor(id), " bob ")
	if err != nil {
		t.Fatal(err)
	}
	inv := issued.Invitation
	if inv.Status != StatusPending || inv.SuggestedName != "bob" || inv.CreatedBy != "alice" || !inv.ExpiresAt.Equal(f.now.Add(7*24*time.Hour)) {
		t.Errorf("invitation = %+v", inv)
	}
	if len(issued.Code) < 26 || issued.URL != "http://localhost:7744/join?code="+issued.Code {
		t.Errorf("code %q url %q", issued.Code, issued.URL)
	}
	var stored []byte
	if err := f.st.Task.Reader.QueryRow(`SELECT code_hash FROM invitation WHERE id = ?`, inv.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, Hash(issued.Code)) {
		t.Error("the stored hash is not the code's")
	}
	if err := f.open(issued.Code); err != nil {
		t.Errorf("open a fresh code: %v", err)
	}
	events, revoked := f.security()
	if len(events) != 1 || events[0].Event != EventCreate || events[0].AccountName != "alice" || events[0].SourceIP != "127.0.0.1" || len(revoked) != 0 {
		t.Errorf("events = %+v, revoked = %+v", events, revoked)
	}
	if strings.Contains(string(events[0].Details), issued.Code) {
		t.Error("the security log holds the code")
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE action = ? AND actor_id = 1`, EventCreate); n != 1 {
		t.Errorf("activity entries = %d", n)
	}

	if _, err := f.svc.Create(context.Background(), f.actor(id), " bob "); contract.CodeOf(err) != contract.StepUpRequired {
		t.Errorf("reused step-up: %v", err)
	}
}

func TestStepUpCoversTheExactSuggestedName(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(context.Background(), f.actor(""), "bob")
	if _, err := f.svc.Create(context.Background(), f.actor(f.approve(err)), "mallory"); contract.CodeOf(err) != contract.StepUpRequired {
		t.Errorf("other name: %v", err)
	}
}

func TestReplayedCreateNeverRepeatsTheCode(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(context.Background(), f.actor(""), "")
	a := f.actor(f.approve(err))
	a.Meta.RequestKey = "key"
	a.Meta.RequestHash = write.TextHash("request")
	first, err := f.svc.Create(context.Background(), a, "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Create(context.Background(), a, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Invitation != first.Invitation || first.Code == "" || again.Code != "" || again.URL != "" {
		t.Errorf("first %+v, replay %+v", first, again)
	}
	if n := f.count(`SELECT count(*) FROM idempotency_key WHERE instr(response, ?) > 0`, first.Code); n != 0 {
		t.Error("the stored result holds the code")
	}
	if n := f.count(`SELECT count(*) FROM invitation`); n != 1 {
		t.Errorf("invitations = %d", n)
	}
}

func TestOnlyHumansWithAdministrativeScopeManageInvitations(t *testing.T) {
	f := newFixture(t)
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for name, p := range map[string]auth.Principal{"agent": f.robot, "human without administrative scope": noAdmin} {
		a := Actor{Principal: p}
		if _, err := f.svc.Create(context.Background(), a, ""); contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s create: %v", name, err)
		}
		if _, err := f.svc.Revoke(context.Background(), a, 1); contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s revoke: %v", name, err)
		}
		if _, err := f.svc.List(context.Background(), p); contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s list: %v", name, err)
		}
	}
}

func TestSuggestedNameMustBeFreeAndValid(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE account SET name_skeleton = ? WHERE id = 1`, names.Skeleton("alice"))
	for _, name := range []string{"-bad", "alice", "ALICE"} {
		if _, err := f.svc.Create(context.Background(), f.actor(""), name); contract.CodeOf(err) != contract.InvalidInput {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestRevokedCodeIsRefusedAndRecordedInTheSecurityStore(t *testing.T) {
	f := newFixture(t)
	issued := f.invite("bob")
	inv, err := f.revoke(issued.Invitation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Status != StatusRevoked || inv.RevokedBy != "alice" || !inv.RevokedAt.Equal(f.now) {
		t.Errorf("revoked = %+v", inv)
	}
	if err := f.open(issued.Code); !errors.Is(err, errCodeRevoked) || !Refused(err) || contract.CodeOf(err) != contract.Forbidden {
		t.Errorf("open: %v", err)
	}
	events, revoked := f.security()
	if len(events) != 2 || events[1].Event != EventRevoke {
		t.Errorf("events = %+v", events)
	}
	if len(revoked) != 1 || revoked[0].Kind != store.CredentialInvitation || !bytes.Equal(revoked[0].Ref, Hash(issued.Code)) {
		t.Errorf("revoked = %+v", revoked)
	}
	if _, err := f.svc.Revoke(context.Background(), f.actor(""), issued.Invitation.ID); contract.CodeOf(err) != contract.Conflict {
		t.Errorf("revoke twice: %v", err)
	}
}

func TestRevokeNeedsAnApprovedStepUpForThatInvitation(t *testing.T) {
	f := newFixture(t)
	target, other := f.invite("bob"), f.invite("carol")
	id := target.Invitation.ID
	_, err := f.svc.Revoke(context.Background(), f.actor(""), id)
	pending, _ := errs.DetailsOf(err)
	if pending.StepUpID == "" {
		t.Fatalf("no step-up requested: %v", err)
	}
	_, err = f.svc.Revoke(context.Background(), f.actor(""), other.Invitation.ID)
	for name, stepUpID := range map[string]string{
		"unknown":                         "NOSUCHSTEPUP",
		"not approved":                    pending.StepUpID,
		"approved for another invitation": f.approve(err),
	} {
		if _, err := f.svc.Revoke(context.Background(), f.actor(stepUpID), id); contract.CodeOf(err) != contract.StepUpRequired {
			t.Errorf("%s: %v", name, err)
		}
		if n := f.count(`SELECT count(*) FROM invitation WHERE revoked_at IS NOT NULL`); n != 0 {
			t.Errorf("%s: %d invitations revoked", name, n)
		}
	}
	if _, revoked := f.security(); len(revoked) != 0 {
		t.Errorf("revoked credentials = %+v", revoked)
	}
}

func TestRevokeKeepsTheInvitationWhenTheSecurityStoreFails(t *testing.T) {
	f := newFixture(t)
	issued := f.invite("bob")
	_, err := f.svc.Revoke(context.Background(), f.actor(""), issued.Invitation.ID)
	id := f.approve(err)
	if _, err := f.st.Security.Writer.Exec(`DROP TABLE revoked_credential`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Revoke(context.Background(), f.actor(id), issued.Invitation.ID); err == nil {
		t.Fatal("revoked without a security record")
	}
	if n := f.count(`SELECT count(*) FROM invitation WHERE revoked_at IS NOT NULL`); n != 0 {
		t.Error("the task store changed before the security store")
	}
	if n := f.count(`SELECT count(*) FROM step_up WHERE public_id = ? AND used_at IS NOT NULL`, id); n != 0 {
		t.Error("the step-up was used up")
	}
}

func TestRevokeRefusals(t *testing.T) {
	f := newFixture(t)
	used := f.invite("")
	if err := f.use(used.Invitation.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Revoke(context.Background(), f.actor(""), used.Invitation.ID); !errors.Is(err, errAlreadyUsed) {
		t.Errorf("used: %v", err)
	}
	if _, err := f.svc.Revoke(context.Background(), f.actor(""), 99); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("missing: %v", err)
	}
	f.exec(`INSERT INTO invitation (id, kind, code_hash, account_id, created_at, expires_at) VALUES (50, 'recovery', ?, 1, 1, ?)`, Hash("RECOVER"), f.now.Add(time.Hour).UnixMilli())
	if _, err := f.svc.Revoke(context.Background(), f.actor(""), 50); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("recovery code: %v", err)
	}
	if err := f.open("RECOVER"); !errors.Is(err, errCodeWrong) {
		t.Errorf("open a recovery code: %v", err)
	}
}

func TestCodeWorksOnceAndExpiresAfterSevenDays(t *testing.T) {
	f := newFixture(t)
	first, second := f.invite(""), f.invite("")
	if err := f.use(first.Invitation.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.use(first.Invitation.ID); !errors.Is(err, errCodeUsed) {
		t.Errorf("use twice: %v", err)
	}
	if err := f.open(first.Code); !errors.Is(err, errCodeUsed) || !Refused(err) {
		t.Errorf("open used: %v", err)
	}
	f.now = f.now.Add(Lifetime - time.Millisecond)
	if err := f.open(second.Code); err != nil {
		t.Errorf("just before expiry: %v", err)
	}
	f.now = f.now.Add(time.Millisecond)
	if err := f.open(second.Code); !errors.Is(err, errCodeExpired) || !Refused(err) {
		t.Errorf("at expiry: %v", err)
	}
	if err := f.open("NOSUCHCODE"); !errors.Is(err, errCodeWrong) || !Refused(err) {
		t.Errorf("wrong code: %v", err)
	}
}

func TestListShowsEveryStatusNewestFirst(t *testing.T) {
	f := newFixture(t)
	f.invite("old")
	f.now = f.now.Add(Lifetime)
	used, revoked := f.invite("used"), f.invite("revoked")
	f.invite("pending")
	if err := f.use(used.Invitation.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.revoke(revoked.Invitation.ID); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO invitation (kind, code_hash, account_id, created_at, expires_at) VALUES ('recovery', x'01', 1, 1, 1)`)
	list, err := f.svc.List(context.Background(), f.alice)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, i := range list {
		got = append(got, i.SuggestedName+"="+string(i.Status))
	}
	if want := []string{"pending=pending", "revoked=revoked", "used=used", "old=expired"}; !slices.Equal(got, want) {
		t.Errorf("list = %v, want %v", got, want)
	}
	if list[2].UsedBy != "alice" || list[2].UsedAt.IsZero() {
		t.Errorf("used = %+v", list[2])
	}
}

func TestWithoutStepUpsFailsClosed(t *testing.T) {
	f := newFixture(t)
	svc := New(f.st, f.pipeline, nil)
	if _, err := svc.Create(context.Background(), f.actor("x"), ""); !errors.Is(err, errNotConfigured) {
		t.Errorf("create: %v", err)
	}
}
