package recovery

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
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
		robot: auth.Principal{AccountID: 3, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull},
	}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'bob', 'bob', 'human', 1), (3, 'robot', 'robot', 'agent', 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, state, created_at) VALUES (4, 'carol', 'carol', 'human', 'disabled', 1)`)
	clock := func() time.Time { return f.now }
	f.pipeline = write.New(st, clock)
	f.stepUps = stepup.New(st)
	f.stepUps.Now = clock
	f.svc = New(st, f.pipeline, f.stepUps)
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

func (f *fixture) approved(account string) string {
	f.t.Helper()
	_, err := f.svc.Issue(context.Background(), f.actor(""), account)
	return f.approve(err)
}

func (f *fixture) open(code string) (Pending, error) {
	f.t.Helper()
	var p Pending
	err := f.st.ReadTx(context.Background(), func(q *store.Queries) error {
		var err error
		p, err = Open(context.Background(), q, Hash(code), f.now)
		return err
	})
	return p, err
}

func (f *fixture) use(id int64) error {
	f.t.Helper()
	_, err := f.pipeline.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		return write.Result{}, Use(w, id, f.now)
	})
	return err
}

func (f *fixture) issueEvents() []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		for _, ev := range all {
			if ev.Event == EventIssue {
				out = append(out, ev)
			}
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestIssueByAnotherHumanNeedsStepUpThenShowsTheCodeOnce(t *testing.T) {
	f := newFixture(t)
	id := f.approved(" bob ")
	if n := f.count(`SELECT count(*) FROM invitation`); n != 0 {
		t.Fatalf("%d codes before the step-up was used", n)
	}
	issued, err := f.svc.Issue(context.Background(), f.actor(id), "bob")
	if err != nil {
		t.Fatal(err)
	}
	r := issued.Recovery
	if r.Account != "bob" || r.CreatedBy != "alice" || !r.CreatedAt.Equal(f.now) || !r.ExpiresAt.Equal(f.now.Add(24*time.Hour)) {
		t.Errorf("recovery = %+v", r)
	}
	if len(issued.Code) < 26 || issued.URL != "http://localhost:7744/recover?code="+issued.Code {
		t.Errorf("code %q url %q", issued.Code, issued.URL)
	}
	if n := f.count(`SELECT count(*) FROM invitation WHERE id = ? AND kind = 'recovery' AND account_id = 2 AND created_by = 1 AND code_hash = ?`, r.ID, Hash(issued.Code)); n != 1 {
		t.Error("the stored row is wrong")
	}
	if p, err := f.open(issued.Code); err != nil || p != (Pending{ID: r.ID, AccountID: 2}) {
		t.Errorf("open a fresh code: %+v, %v", p, err)
	}
	evs := f.issueEvents()
	if len(evs) != 1 || evs[0].AccountName != "alice" || evs[0].SourceIP != "127.0.0.1" || !strings.Contains(string(evs[0].Details), `"account":"bob"`) || strings.Contains(string(evs[0].Details), issued.Code) {
		t.Errorf("events = %+v", evs)
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE action = ? AND actor_id = 1`, EventIssue); n != 1 {
		t.Errorf("activity entries = %d", n)
	}
	if _, err := f.svc.Issue(context.Background(), f.actor(id), "bob"); contract.CodeOf(err) != contract.StepUpRequired {
		t.Errorf("reused step-up: %v", err)
	}
}

func TestStepUpCoversTheExactAccount(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (5, 'dave', 'dave', 'human', 1)`)
	if _, err := f.svc.Issue(context.Background(), f.actor(f.approved("bob")), "dave"); contract.CodeOf(err) != contract.StepUpRequired {
		t.Errorf("other account: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM invitation`); n != 0 {
		t.Errorf("codes = %d", n)
	}
}

func TestIssueRefusals(t *testing.T) {
	f := newFixture(t)
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for _, c := range []struct {
		name    string
		caller  auth.Principal
		account string
		want    error
		code    contract.Code
	}{
		{"own account", f.alice, "alice", errOwnAccount, contract.Forbidden},
		{"agent caller", f.robot, "bob", nil, contract.Forbidden},
		{"caller without administrative scope", noAdmin, "bob", nil, contract.Forbidden},
		{"unknown account", f.alice, "nobody", errNoAccount, contract.NotFound},
		{"no account", f.alice, "", errNoAccount, contract.NotFound},
		{"agent account", f.alice, "robot", errHumansOnly, contract.Forbidden},
		{"disabled account", f.alice, "carol", errDisabled, contract.Conflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, stepUpID := range []string{"", "SOMESTEPUP"} {
				a := f.actor(stepUpID)
				a.Principal = c.caller
				_, err := f.svc.Issue(context.Background(), a, c.account)
				if contract.CodeOf(err) != c.code || (c.want != nil && !errors.Is(err, c.want)) {
					t.Errorf("step-up %q: %v", stepUpID, err)
				}
			}
		})
	}
	if n := f.count(`SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("%d step-ups were requested for refused calls", n)
	}
}

func TestReplayedIssueNeverRepeatsTheCode(t *testing.T) {
	f := newFixture(t)
	a := f.actor(f.approved("bob"))
	a.Meta.RequestKey = "key"
	a.Meta.RequestHash = write.TextHash("request")
	first, err := f.svc.Issue(context.Background(), a, "bob")
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Issue(context.Background(), a, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if again.Recovery != first.Recovery || first.Code == "" || again.Code != "" || again.URL != "" {
		t.Errorf("first %+v, replay %+v", first, again)
	}
	if n := f.count(`SELECT count(*) FROM idempotency_key WHERE instr(response, ?) > 0`, first.Code); n != 0 {
		t.Error("the stored result holds the code")
	}
}

func TestIssueOnHostNeedsNoAccountAndStoresNoCreator(t *testing.T) {
	f := newFixture(t)
	svc := New(f.st, f.pipeline, nil)
	issued, err := svc.IssueOnHost(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if p, err := f.open(issued.Code); err != nil || p.AccountID != 1 {
		t.Errorf("open: %+v, %v", p, err)
	}
	var createdBy sql.NullInt64
	if err := f.st.Task.Reader.QueryRow(`SELECT created_by FROM invitation WHERE id = ?`, issued.Recovery.ID).Scan(&createdBy); err != nil || createdBy.Valid {
		t.Errorf("created_by = %+v, %v", createdBy, err)
	}
	evs := f.issueEvents()
	if len(evs) != 1 || evs[0].AccountID != 0 || evs[0].Interface != "cli" || !strings.Contains(string(evs[0].Details), `"on_host":true`) {
		t.Errorf("events = %+v", evs)
	}
	for name, want := range map[string]error{"nobody": errNoAccount, "robot": errHumansOnly, "carol": errDisabled} {
		if _, err := svc.IssueOnHost(context.Background(), name); !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestIssueRollsBackWhenTheSecurityStoreFails(t *testing.T) {
	f := newFixture(t)
	id := f.approved("bob")
	if _, err := f.st.Security.Writer.Exec(`DROP TABLE security_event`); err != nil {
		t.Fatal(err)
	}
	if issued, err := f.svc.Issue(context.Background(), f.actor(id), "bob"); err == nil || issued.Code != "" {
		t.Fatalf("issued %+v without a security record: %v", issued, err)
	}
	if n := f.count(`SELECT (SELECT count(*) FROM invitation) + (SELECT count(*) FROM step_up WHERE used_at IS NOT NULL)`); n != 0 {
		t.Error("the task store changed")
	}
}

func TestCodeWorksOnceAndExpiresAfterADay(t *testing.T) {
	f := newFixture(t)
	issue := func() Issued {
		issued, err := f.svc.IssueOnHost(context.Background(), "bob")
		if err != nil {
			t.Fatal(err)
		}
		return issued
	}
	first, second, third := issue(), issue(), issue()
	if err := f.use(first.Recovery.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM invitation WHERE id = ? AND used_at = ? AND used_by_account_id = 2`, first.Recovery.ID, f.now.UnixMilli()); n != 1 {
		t.Error("the code is not marked used by its account")
	}
	if err := f.use(first.Recovery.ID); !errors.Is(err, errCodeUsed) {
		t.Errorf("use twice: %v", err)
	}
	f.exec(`UPDATE invitation SET revoked_at = 1 WHERE id = ?`, third.Recovery.ID)
	f.exec(`INSERT INTO invitation (kind, code_hash, created_at, expires_at) VALUES ('invite', ?, 1, ?)`, Hash("INVITE"), f.now.Add(time.Hour).UnixMilli())
	for code, want := range map[string]error{first.Code: errCodeUsed, third.Code: errCodeRevoked, "NOSUCHCODE": errCodeWrong, "INVITE": errCodeWrong} {
		if _, err := f.open(code); !errors.Is(err, want) || !Refused(err) || contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("want %v, got %v", want, err)
		}
	}
	f.now = f.now.Add(Lifetime - time.Millisecond)
	if _, err := f.open(second.Code); err != nil {
		t.Errorf("just before expiry: %v", err)
	}
	f.now = f.now.Add(time.Millisecond)
	if _, err := f.open(second.Code); !errors.Is(err, errCodeExpired) || !Refused(err) {
		t.Errorf("at expiry: %v", err)
	}
}

func TestIssueWithoutStepUpsFailsClosed(t *testing.T) {
	f := newFixture(t)
	if _, err := New(f.st, f.pipeline, nil).Issue(context.Background(), f.actor("x"), "bob"); !errors.Is(err, errNotConfigured) {
		t.Errorf("issue: %v", err)
	}
}
