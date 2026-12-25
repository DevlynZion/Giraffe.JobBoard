package enroll

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const source = "192.0.2.7"

type fixture struct {
	t        *testing.T
	st       *store.Store
	svc      *Service
	stepUps  *stepup.Service
	tokens   *token.Service
	pipeline *write.Pipeline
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
	f := &fixture{
		t:     t,
		st:    st,
		now:   time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
		alice: auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull},
	}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', ?, 'human', 1)`, names.Skeleton("alice"))
	f.exec(`INSERT INTO board (id, key, name, default_branch, created_at, updated_at) VALUES (1, 'GJ', 'Jobs', 'main', 1, 1), (2, 'WEB', 'Web', 'main', 1, 1)`)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (2, 1, 1)`)
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (5, 'claude', 'Claude', 'builtin', 1)`)
	clock := func() time.Time { return f.now }
	f.pipeline = write.New(st, clock)
	f.stepUps = stepup.New(st)
	f.stepUps.Now = clock
	f.tokens = token.NewService(st, nil)
	f.tokens.Now = clock
	f.svc = New(st, f.pipeline, f.stepUps, f.tokens)
	f.svc.Now = clock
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
	return Actor{Principal: f.alice, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: source}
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

func (f *fixture) create(boardKey string, o Options) Issued {
	f.t.Helper()
	_, err := f.svc.Create(context.Background(), f.actor(""), boardKey, o)
	issued, err := f.svc.Create(context.Background(), f.actor(f.approve(err)), boardKey, o)
	if err != nil {
		f.t.Fatalf("Create: %v", err)
	}
	return issued
}

func (f *fixture) revoke(boardKey string, id int64) (Credential, error) {
	f.t.Helper()
	_, err := f.svc.Revoke(context.Background(), f.actor(""), boardKey, id)
	return f.svc.Revoke(context.Background(), f.actor(f.approve(err)), boardKey, id)
}

func (f *fixture) enroll(r Request) (Enrolled, error) {
	r.SourceIP = source
	return f.svc.Enroll(context.Background(), r)
}

func (f *fixture) mustEnroll(r Request) Enrolled {
	f.t.Helper()
	out, err := f.enroll(r)
	if err != nil {
		f.t.Fatalf("Enroll(%+v): %v", r, err)
	}
	return out
}

func (f *fixture) security(event string) (events []store.SecurityEvent, revoked []store.RevokedCredential) {
	f.t.Helper()
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		if err != nil {
			return err
		}
		for _, ev := range all {
			if ev.Event == event {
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

func ptr(n int64) *int64 { return &n }

func wantCode(t *testing.T, name string, err error, code contract.Code, reason string) {
	t.Helper()
	if contract.CodeOf(err) != code || !strings.Contains(err.Error(), reason) {
		t.Errorf("%s: %v (code %s), want %s with %q", name, err, contract.CodeOf(err), code, reason)
	}
}

func TestCreateUsesTheSettingsAndShowsTheSecretOnce(t *testing.T) {
	f := newFixture(t)
	issued := f.create("GJ", Options{})
	c := issued.Credential
	if c.Board != "GJ" || c.Status != StatusActive || c.CreatedBy != "alice" || c.MaxUses != 50 || c.UseCount != 0 || !c.ExpiresAt.Equal(f.now.Add(30*24*time.Hour)) {
		t.Errorf("credential = %+v", c)
	}
	if !regexp.MustCompile(`^jbe_[A-Z2-7]{26}$`).MatchString(issued.Secret) {
		t.Errorf("secret = %q", issued.Secret)
	}
	var stored []byte
	if err := f.st.Task.Reader.QueryRow(`SELECT secret_hash FROM enrollment_credential WHERE id = ?`, c.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, Hash(issued.Secret)) {
		t.Error("the stored hash is not the secret's")
	}
	events, _ := f.security(EventCreate)
	if len(events) != 1 || events[0].AccountName != "alice" || events[0].SourceIP != source || strings.Contains(string(events[0].Details), issued.Secret) {
		t.Errorf("events = %+v", events)
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE action = ? AND board_id = 1 AND actor_id = 1`, EventCreate); n != 1 {
		t.Errorf("activity entries = %d", n)
	}

	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('enrollment_lifetime_ms', '3600000', 1), ('enrollment_max_uses', '3', 1)`)
	if c := f.create("GJ", Options{}).Credential; c.MaxUses != 3 || !c.ExpiresAt.Equal(f.now.Add(time.Hour)) {
		t.Errorf("with changed settings = %+v", c)
	}
	if c := f.create("GJ", Options{LifetimeSeconds: ptr(60), MaxUses: ptr(7)}).Credential; c.MaxUses != 7 || !c.ExpiresAt.Equal(f.now.Add(time.Minute)) {
		t.Errorf("with given limits = %+v", c)
	}
}

func TestReplayedCreateNeverRepeatsTheSecret(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(context.Background(), f.actor(""), "GJ", Options{})
	a := f.actor(f.approve(err))
	a.Meta.RequestKey = "key"
	a.Meta.RequestHash = write.TextHash("request")
	first, err := f.svc.Create(context.Background(), a, "GJ", Options{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Create(context.Background(), a, "GJ", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if first.Secret == "" || again.Secret != "" || again.Credential != first.Credential {
		t.Errorf("first = %+v, again = %+v", first, again)
	}
}

func TestStepUpCoversBoardLifetimeAndUses(t *testing.T) {
	f := newFixture(t)
	for name, change := range map[string]func(boardKey *string, o *Options){
		"board":    func(boardKey *string, _ *Options) { *boardKey = "WEB" },
		"lifetime": func(_ *string, o *Options) { o.LifetimeSeconds = ptr(86400 * 365) },
		"max uses": func(_ *string, o *Options) { o.MaxUses = ptr(5000) },
	} {
		boardKey, o := "GJ", Options{}
		_, err := f.svc.Create(context.Background(), f.actor(""), boardKey, o)
		id := f.approve(err)
		change(&boardKey, &o)
		_, err = f.svc.Create(context.Background(), f.actor(id), boardKey, o)
		wantCode(t, name, err, contract.StepUpRequired, "")
	}
	if n := f.count(`SELECT count(*) FROM enrollment_credential`); n != 0 {
		t.Errorf("%d credentials created", n)
	}
}

func TestCreateRefusals(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE board SET archived_at = 1 WHERE id = 2`)
	agent := Actor{Principal: auth.Principal{AccountID: 9, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}}
	env := Actor{Principal: auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeNoAdmin}}
	for _, c := range []struct {
		name   string
		actor  Actor
		board  string
		o      Options
		code   contract.Code
		reason string
	}{
		{"agent", agent, "GJ", Options{}, contract.Forbidden, ""},
		{"token from the environment", env, "GJ", Options{}, contract.Forbidden, ""},
		{"unknown board", f.actor(""), "NOPE", Options{}, contract.NotFound, "no such board"},
		{"archived board", f.actor(""), "WEB", Options{}, contract.Conflict, "archived"},
		{"too short", f.actor(""), "GJ", Options{LifetimeSeconds: ptr(59)}, contract.InvalidInput, "at least 60"},
		{"too long", f.actor(""), "GJ", Options{LifetimeSeconds: ptr(1 << 62)}, contract.InvalidInput, "at most 3153600000"},
		{"no uses", f.actor(""), "GJ", Options{MaxUses: ptr(0)}, contract.InvalidInput, "at least 1"},
	} {
		_, err := f.svc.Create(context.Background(), c.actor, c.board, c.o)
		wantCode(t, c.name, err, c.code, c.reason)
	}
	if _, err := f.svc.List(context.Background(), agent.Principal, "GJ"); contract.CodeOf(err) != contract.Forbidden {
		t.Errorf("agent list: %v", err)
	}
	if _, err := f.svc.Revoke(context.Background(), agent, "GJ", 1); contract.CodeOf(err) != contract.Forbidden {
		t.Errorf("agent revoke: %v", err)
	}
}

func TestListShowsStatusPerBoard(t *testing.T) {
	f := newFixture(t)
	exhausted := f.create("GJ", Options{MaxUses: ptr(1)})
	f.mustEnroll(Request{Secret: exhausted.Secret, Folder: "a"})
	expired := f.create("GJ", Options{LifetimeSeconds: ptr(60)})
	revoked := f.create("GJ", Options{})
	if _, err := f.revoke("GJ", revoked.Credential.ID); err != nil {
		t.Fatal(err)
	}
	active := f.create("GJ", Options{})
	other := f.create("WEB", Options{})
	f.now = f.now.Add(time.Minute)
	list, err := f.svc.List(context.Background(), f.alice, "GJ")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		id     int64
		status Status
	}{{active.Credential.ID, StatusActive}, {revoked.Credential.ID, StatusRevoked}, {expired.Credential.ID, StatusExpired}, {exhausted.Credential.ID, StatusExhausted}}
	if len(list) != len(want) {
		t.Fatalf("list = %+v", list)
	}
	for i, w := range want {
		if list[i].ID != w.id || list[i].Status != w.status {
			t.Errorf("list[%d] = %+v, want %+v", i, list[i], w)
		}
	}
	if list, err := f.svc.List(context.Background(), f.alice, "WEB"); err != nil || len(list) != 1 || list[0].ID != other.Credential.ID {
		t.Errorf("other board = %+v, %v", list, err)
	}
}

func TestRevokeWritesTheSecurityStore(t *testing.T) {
	f := newFixture(t)
	issued := f.create("GJ", Options{})
	id := issued.Credential.ID
	_, err := f.svc.Revoke(context.Background(), f.actor(""), "WEB", id)
	wantCode(t, "through another board", err, contract.NotFound, "on this board")
	c, err := f.revoke("GJ", id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != StatusRevoked || c.RevokedBy != "alice" || !c.RevokedAt.Equal(f.now) {
		t.Errorf("revoked = %+v", c)
	}
	events, revoked := f.security(EventRevoke)
	if len(events) != 1 || len(revoked) != 1 || revoked[0].Kind != store.CredentialEnrollment || !bytes.Equal(revoked[0].Ref, Hash(issued.Secret)) {
		t.Errorf("events = %+v, revoked = %+v", events, revoked)
	}
	_, err = f.svc.Revoke(context.Background(), f.actor(""), "GJ", id)
	wantCode(t, "twice", err, contract.Conflict, "already revoked")
}

func TestRevokeKeepsTheCredentialWhenTheSecurityStoreFails(t *testing.T) {
	f := newFixture(t)
	id := f.create("GJ", Options{}).Credential.ID
	_, err := f.svc.Revoke(context.Background(), f.actor(""), "GJ", id)
	stepUp := f.approve(err)
	if _, err := f.st.Security.Writer.Exec(`DROP TABLE revoked_credential`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Revoke(context.Background(), f.actor(stepUp), "GJ", id); err == nil {
		t.Fatal("revoked without a security record")
	}
	if n := f.count(`SELECT count(*) FROM enrollment_credential WHERE revoked_at IS NOT NULL`); n != 0 {
		t.Error("the task store changed before the security store")
	}
}

func TestEnrollCreatesTheWorktreeIdentity(t *testing.T) {
	f := newFixture(t)
	issued := f.create("GJ", Options{})
	got := f.mustEnroll(Request{Secret: issued.Secret, ProductKey: "claude", Folder: "feat-login"})
	if got.Account != "claude@feat-login" || !regexp.MustCompile(`^w_[a-z2-7]{16}$`).MatchString(got.WorktreeUID) {
		t.Fatalf("enrolled = %+v", got)
	}
	p, err := f.tokens.Authenticate(context.Background(), token.Presented{Token: got.Token, Source: token.SourceStore})
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != auth.KindAgent || p.Name != got.Account || p.CanAdminister() {
		t.Errorf("principal = %+v", p)
	}
	if n := f.count(`SELECT count(*) FROM account WHERE id = ? AND agent_product_id = 5 AND enrolled_via = ?`, p.AccountID, issued.Credential.ID); n != 1 {
		t.Error("the account does not record its product and credential")
	}
	if n := f.count(`SELECT count(*) FROM worktree WHERE worktree_uid = ? AND account_id = ? AND board_id = 1 AND folder_name = 'feat-login' AND enrolled_at = ?`, got.WorktreeUID, p.AccountID, f.now.UnixMilli()); n != 1 {
		t.Error("no matching worktree row")
	}
	boards, err := board.New(f.st, f.pipeline, f.stepUps).List(context.Background(), p.AccountID, false)
	if err != nil || len(boards) != 1 || boards[0].Key != "GJ" {
		t.Errorf("boards of the agent = %+v, %v", boards, err)
	}
	if n := f.count(`SELECT count(*) FROM api_token WHERE account_id = ? AND label = ?`, p.AccountID, "worktree "+got.WorktreeUID); n != 1 {
		t.Errorf("labelled tokens = %d", n)
	}
	if n := f.count(`SELECT use_count FROM enrollment_credential WHERE id = ?`, issued.Credential.ID); n != 1 {
		t.Errorf("use_count = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE action = ? AND board_id = 1`, EventEnroll); n != 1 {
		t.Errorf("activity entries = %d", n)
	}
	events, _ := f.security(EventEnroll)
	if len(events) != 1 || events[0].AccountID != p.AccountID || events[0].AccountName != got.Account || events[0].TokenID != p.TokenID || events[0].SourceIP != source {
		t.Fatalf("events = %+v", events)
	}
	if d := string(events[0].Details); !strings.Contains(d, got.WorktreeUID) || strings.Contains(d, got.Token) || strings.Contains(d, issued.Secret) {
		t.Errorf("details = %s", d)
	}
}

func TestEnrollingTheSameWorktreeMakesAnotherIdentity(t *testing.T) {
	f := newFixture(t)
	secret := f.create("GJ", Options{}).Secret
	r := Request{Secret: secret, ProductKey: "claude", Folder: "feat-login"}
	first, second := f.mustEnroll(r), f.mustEnroll(r)
	if second.Account != "claude@feat-login-2" || second.WorktreeUID == first.WorktreeUID || second.Token == first.Token {
		t.Errorf("first = %+v, second = %+v", first, second)
	}
	if n := f.count(`SELECT count(*) FROM (SELECT account_id FROM api_token GROUP BY account_id HAVING count(*) > 1)`); n != 0 {
		t.Error("an account got a second token")
	}
}

func TestEnrollNames(t *testing.T) {
	f := newFixture(t)
	secret := f.create("GJ", Options{}).Secret
	long := strings.Repeat("x", 100)
	for _, c := range []struct {
		name string
		r    Request
		want string
	}{
		{"no product", Request{Folder: "fix-auth"}, "agent@fix-auth"},
		{"override", Request{AgentName: " claude-reviewer ", ProductKey: "claude", Folder: "fix-auth"}, "claude-reviewer"},
		{"override taken", Request{AgentName: "claude-reviewer", Folder: "fix-auth"}, "claude-reviewer-2"},
		{"override taken by a human", Request{AgentName: "alice", Folder: "fix-auth"}, "alice-2"},
		{"override that looks like a human", Request{AgentName: "alic\u00e9", Folder: "fix-auth"}, "alic\u00e9-3"},
		{"characters a name cannot hold", Request{ProductKey: "claude", Folder: " My feature (2) "}, "claude@My-feature-2"},
		{"accents", Request{Folder: "caf\u00e9"}, "agent@caf\u00e9"},
		{"nothing left", Request{Folder: "###"}, "agent@worktree"},
		{"long folder", Request{Folder: long}, "agent@" + long[:53]},
		{"long folder taken", Request{Folder: long}, "agent@" + long[:53] + "-2"},
	} {
		c.r.Secret = secret
		if got, err := f.enroll(c.r); err != nil || got.Account != c.want {
			t.Errorf("%s: %q, %v, want %q", c.name, got.Account, err, c.want)
		}
	}
}

func TestTakenNameTooLongForASuffixNamesTheRequestField(t *testing.T) {
	f := newFixture(t)
	r := Request{Secret: f.create("GJ", Options{}).Secret, AgentName: strings.Repeat("a", 64), Folder: "a"}
	f.mustEnroll(r)
	_, err := f.enroll(r)
	wantCode(t, "taken long name", err, contract.InvalidInput, "too long to add a suffix")
	if d, _ := errs.DetailsOf(err); d.Field != "agent_name" {
		t.Errorf("field = %q, want agent_name", d.Field)
	}
}

func TestDescribeLifetime(t *testing.T) {
	for d, want := range map[time.Duration]string{
		24 * time.Hour:      "1 day",
		30 * 24 * time.Hour: "30 days",
		90 * time.Minute:    "1h30m0s",
	} {
		if got := describeLifetime(d); got != want {
			t.Errorf("describeLifetime(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestEnrollRefusesBadInputWithoutCountingAUse(t *testing.T) {
	f := newFixture(t)
	failures := auth.NewFailureCounter()
	f.svc.Failures = failures
	issued := f.create("GJ", Options{})
	for _, c := range []struct {
		name   string
		r      Request
		code   contract.Code
		reason string
	}{
		{"no credential", Request{Folder: "a"}, contract.InvalidInput, "credential"},
		{"no folder", Request{Secret: issued.Secret}, contract.InvalidInput, "worktree_folder"},
		{"path", Request{Secret: issued.Secret, Folder: "/home/me/a"}, contract.InvalidInput, "not its path"},
		{"Windows path", Request{Secret: issued.Secret, Folder: `C:\a`}, contract.InvalidInput, "not its path"},
		{"control character", Request{Secret: issued.Secret, Folder: "a\x1bb"}, contract.InvalidInput, "control"},
		{"broken text", Request{Secret: issued.Secret, Folder: "a\xff"}, contract.InvalidInput, "UTF-8"},
		{"long folder", Request{Secret: issued.Secret, Folder: strings.Repeat("a", 256)}, contract.TooLarge, "255"},
		{"bad name", Request{Secret: issued.Secret, AgentName: "no spaces", Folder: "a"}, contract.InvalidInput, "agent_name"},
		{"unknown product", Request{Secret: issued.Secret, ProductKey: "nope", Folder: "a"}, contract.InvalidInput, "product_key"},
	} {
		_, err := f.enroll(c.r)
		wantCode(t, c.name, err, c.code, c.reason)
	}
	if n := f.count(`SELECT use_count FROM enrollment_credential`); n != 0 {
		t.Errorf("use_count = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM account WHERE kind = 'agent'`); n != 0 {
		t.Errorf("%d agents created", n)
	}
	if n := failures.Failures(source).Count; n != 0 {
		t.Errorf("%d failures counted", n)
	}
}

func TestEnrollRefusesCredentials(t *testing.T) {
	f := newFixture(t)
	failures := auth.NewFailureCounter()
	f.svc.Failures = failures
	expired := f.create("GJ", Options{LifetimeSeconds: ptr(60)})
	f.now = f.now.Add(time.Minute - time.Millisecond)
	f.mustEnroll(Request{Secret: expired.Secret, Folder: "in-time"})
	f.now = f.now.Add(time.Millisecond)
	revoked := f.create("GJ", Options{})
	if _, err := f.revoke("GJ", revoked.Credential.ID); err != nil {
		t.Fatal(err)
	}
	exhausted := f.create("GJ", Options{MaxUses: ptr(1)})
	f.mustEnroll(Request{Secret: exhausted.Secret, Folder: "last-use"})
	archived := f.create("WEB", Options{})
	f.exec(`UPDATE board SET archived_at = 1 WHERE id = 2`)
	agents := f.count(`SELECT count(*) FROM account`)
	cases := []struct{ name, secret, reason string }{
		{"wrong", "jbe_NOPE", "not valid"},
		{"expired", expired.Secret, "expired"},
		{"revoked", revoked.Secret, "revoked"},
		{"exhausted", exhausted.Secret, "maximum number of uses"},
		{"board archived", archived.Secret, "archived"},
	}
	for _, c := range cases {
		_, err := f.enroll(Request{Secret: c.secret, Folder: "a"})
		wantCode(t, c.name, err, contract.NotEnrolled, c.reason)
	}
	if n := f.count(`SELECT count(*) FROM account`); n != agents {
		t.Errorf("accounts = %d, want %d", n, agents)
	}
	if n := failures.Failures(source).Count; n != len(cases) {
		t.Errorf("failures = %d, want %d", n, len(cases))
	}
}

func TestCheckTellsTheStateWithoutUsingIt(t *testing.T) {
	f := newFixture(t)
	failures := auth.NewFailureCounter()
	f.svc.Failures = failures
	issued := f.create("GJ", Options{MaxUses: ptr(2), LifetimeSeconds: ptr(60)})
	f.mustEnroll(Request{Secret: issued.Secret, Folder: "a"})
	want := func(status Status, uses int64) {
		t.Helper()
		got, err := f.svc.Check(context.Background(), " "+issued.Secret+" ", source)
		if err != nil || got.Status != status || got.UseCount != uses || got.MaxUses != 2 || got.Board != "GJ" || !got.ExpiresAt.Equal(issued.Credential.ExpiresAt) {
			t.Errorf("checked = %+v, %v; want %s after %d uses", got, err, status, uses)
		}
	}
	want(StatusActive, 1)
	want(StatusActive, 1)
	f.mustEnroll(Request{Secret: issued.Secret, Folder: "b"})
	want(StatusExhausted, 2)
	f.now = f.now.Add(time.Minute)
	want(StatusExpired, 2)
	if _, err := f.revoke("GJ", issued.Credential.ID); err != nil {
		t.Fatal(err)
	}
	want(StatusRevoked, 2)
	if n := failures.Failures(source).Count; n != 0 {
		t.Errorf("known credentials counted %d failures", n)
	}

	archived := f.create("WEB", Options{})
	f.exec(`UPDATE board SET archived_at = 1 WHERE id = 2`)
	refused := func(name, secret string, code contract.Code, reason string) {
		t.Helper()
		got, err := f.svc.Check(context.Background(), secret, source)
		wantCode(t, name, err, code, reason)
		if got != (Credential{}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	refused("wrong", "jbe_NOPE", contract.NotEnrolled, "not valid")
	refused("board archived", archived.Secret, contract.NotEnrolled, "archived")
	refused("empty", " ", contract.InvalidInput, "required")
	if n := failures.Failures(source).Count; n != 2 {
		t.Errorf("failures = %d, want 2", n)
	}
	f.svc.Lockout = gate{errs.ErrRateLimited}
	refused("wrong while locked out", "jbe_NOPE", contract.RateLimited, "")
	want(StatusRevoked, 2)
	f.svc.Limiter = gate{errs.ErrRateLimited}
	refused("over the limit", issued.Secret, contract.RateLimited, "")
}

type gate struct{ err error }

func (g gate) AllowEnrollment(string) error { return g.err }

func (g gate) CheckSource(string) error { return g.err }

func TestEnrollLimits(t *testing.T) {
	f := newFixture(t)
	secret := f.create("GJ", Options{}).Secret
	limited := gate{errs.ErrRateLimited}
	f.svc.Lockout = limited
	if _, err := f.enroll(Request{Secret: "jbe_NOPE", Folder: "a"}); contract.CodeOf(err) != contract.RateLimited {
		t.Errorf("wrong credential while locked out: %v", err)
	}
	f.mustEnroll(Request{Secret: secret, Folder: "a"})
	f.svc.Limiter = limited
	if _, err := f.enroll(Request{Secret: secret, Folder: "a"}); contract.CodeOf(err) != contract.RateLimited {
		t.Errorf("over the limit: %v", err)
	}
}

func TestEnrollFailsWhenTheSecurityLogFails(t *testing.T) {
	f := newFixture(t)
	secret := f.create("GJ", Options{}).Secret
	if err := f.st.Security.Writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.enroll(Request{Secret: secret, Folder: "a"}); err == nil {
		t.Fatal("enrolled without a security record")
	}
	if n := f.count(`SELECT (SELECT count(*) FROM worktree) + (SELECT count(*) FROM api_token) + (SELECT use_count FROM enrollment_credential)`); n != 0 {
		t.Error("the refused enrollment left something behind")
	}
}

func TestConcurrentEnrollmentsNeverExceedMaxUses(t *testing.T) {
	f := newFixture(t)
	const uses, attempts = 5, 20
	secret := f.create("GJ", Options{MaxUses: ptr(uses)}).Secret
	results := make([]error, attempts)
	enrolled := make([]Enrolled, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Go(func() { enrolled[i], results[i] = f.enroll(Request{Secret: secret, Folder: "same"}) })
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, err := range results {
		if err == nil {
			seen[enrolled[i].Account] = true
		} else if contract.CodeOf(err) != contract.NotEnrolled {
			t.Errorf("attempt %d: %v", i, err)
		}
	}
	if len(seen) != uses {
		t.Errorf("%d agents enrolled, want %d", len(seen), uses)
	}
	if n := f.count(`SELECT use_count FROM enrollment_credential`); n != uses {
		t.Errorf("use_count = %d, want %d", n, uses)
	}
}
