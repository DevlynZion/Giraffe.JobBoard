package account

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type tokensFixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Tokens
	tokens  *token.Service
	stepUps *stepup.Service
	now     time.Time
	alice   auth.Principal
	bob     auth.Principal
	robot   auth.Principal
}

func newTokensFixture(t *testing.T) *tokensFixture {
	t.Helper()
	st, accounts := setup(t)
	exec(t, st, `INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f := &tokensFixture{t: t, st: st, now: fixedNow}
	clock := func() time.Time { return f.now }
	f.tokens = token.NewService(st, nil)
	f.tokens.Now = clock
	f.stepUps = stepup.New(st)
	f.stepUps.Now = clock
	f.svc = NewTokens(st, write.New(st, clock), f.tokens, f.stepUps)
	principal := func(a Account) auth.Principal {
		return auth.Principal{AccountID: a.ID, Kind: a.Kind, Name: a.Name, Scope: auth.ScopeFull}
	}
	f.alice = principal(human(t, accounts, "alice"))
	f.bob = principal(human(t, accounts, "bob"))
	f.robot = principal(agent(t, accounts, "robot"))
	return f
}

func (f *tokensFixture) actor(p auth.Principal, stepUpID string) TokenActor {
	return TokenActor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: "127.0.0.1"}
}

func (f *tokensFixture) issue(p auth.Principal, label string) token.Issued {
	f.t.Helper()
	issued, err := f.tokens.Issue(context.Background(), p.AccountID, label, time.Time{}, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return issued
}

func (f *tokensFixture) works(plain string) bool {
	f.t.Helper()
	_, err := f.tokens.Authenticate(context.Background(), token.Presented{Token: plain, Source: token.SourceStore})
	return err == nil
}

func (f *tokensFixture) approve(err error) string {
	f.t.Helper()
	d, _ := errs.DetailsOf(err)
	if !errors.Is(err, errs.ErrStepUpRequired) || d.StepUpID == "" {
		f.t.Fatalf("want step_up_required with a step-up, got %v", err)
	}
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (?, randomblob(32), 1, ?, ?, ?)`,
		f.alice.AccountID, f.now.UnixMilli(), f.now.Add(time.Hour).UnixMilli(), f.now.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, session); err != nil {
		f.t.Fatal(err)
	}
	return d.StepUpID
}

func (f *tokensFixture) events(name string) []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		for _, ev := range all {
			if ev.Event == name {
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

func TestListOwnTokensShowsOnlyLiveOnesOfTheCaller(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	laptop := f.issue(f.robot, "worktree one")
	gone := f.issue(f.robot, "old")
	f.issue(f.alice, "cli")
	if err := f.tokens.Revoke(ctx, gone.ID, 0); err != nil {
		t.Fatal(err)
	}
	if !f.works(laptop.Token) {
		t.Fatal("the token does not work")
	}
	list, err := f.svc.ListOwn(ctx, f.robot)
	if err != nil {
		t.Fatal(err)
	}
	want := Token{ID: laptop.ID, Label: "worktree one", Hint: laptop.Hint, CreatedAt: fixedNow, LastUsedAt: fixedNow}
	if len(list) != 1 || list[0] != want {
		t.Errorf("list = %+v, want %+v", list, want)
	}
	if _, err := f.svc.ListOwn(ctx, auth.Principal{}); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Errorf("no caller: %v", err)
	}
}

func TestRevokeOwnTokenNeedsNoStepUp(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for _, p := range []auth.Principal{f.robot, f.bob, noAdmin} {
		issued := f.issue(p, "")
		if err := f.svc.RevokeOwn(ctx, f.actor(p, ""), issued.ID); err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		if f.works(issued.Token) {
			t.Errorf("%s: the revoked token still works", p.Name)
		}
		wantCode(t, f.svc.RevokeOwn(ctx, f.actor(p, ""), issued.ID), contract.Conflict, "already revoked")
	}
	evs := f.events(token.EventRevoke)
	if len(evs) != 3 || evs[0].AccountName != "robot" || evs[0].Interface != "api" || evs[0].SourceIP != "127.0.0.1" || !strings.Contains(string(evs[0].Details), `"revoked_by_name":"robot"`) {
		t.Errorf("events = %+v", evs)
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM activity WHERE action = 'token.revoke' AND actor_id = ?`, f.robot.AccountID); n != 1 {
		t.Errorf("activity entries = %d", n)
	}
}

func TestRevokeOwnHidesTokensOfOthers(t *testing.T) {
	f := newTokensFixture(t)
	issued := f.issue(f.bob, "")
	for _, id := range []int64{issued.ID, 999} {
		wantCode(t, f.svc.RevokeOwn(context.Background(), f.actor(f.alice, ""), id), contract.NotFound, "no such token")
	}
	if !f.works(issued.Token) {
		t.Error("bob's token was revoked")
	}
}

func TestRevokeTokenOfAnotherAccountNeedsStepUp(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	first, second := f.issue(f.robot, "worktree one"), f.issue(f.robot, "")
	id := f.approve(f.svc.RevokeOf(ctx, f.actor(f.alice, ""), "robot", first.ID))
	if !f.works(first.Token) {
		t.Fatal("revoked before the step-up was used")
	}
	current, err := f.stepUps.Get(ctx, f.alice.AccountID, id)
	if err != nil || !strings.Contains(current.Description, `robot (agent), ending in `+first.Hint+`, labelled "worktree one"`) {
		t.Errorf("description = %q, %v", current.Description, err)
	}
	wantCode(t, f.svc.RevokeOf(ctx, f.actor(f.alice, id), "robot", second.ID), contract.StepUpRequired, "different parameters")
	if err := f.svc.RevokeOf(ctx, f.actor(f.alice, id), "robot", first.ID); err != nil {
		t.Fatal(err)
	}
	if f.works(first.Token) || !f.works(second.Token) {
		t.Error("the wrong token was revoked")
	}
	wantCode(t, f.svc.RevokeOf(ctx, f.actor(f.alice, id), "robot", second.ID), contract.StepUpRequired, "already used")
	evs := f.events(token.EventRevoke)
	if len(evs) != 1 || evs[0].AccountName != "robot" || evs[0].TokenID != first.ID || !strings.Contains(string(evs[0].Details), `"revoked_by_name":"alice"`) {
		t.Errorf("events = %+v", evs)
	}
}

func TestRevokeRetriedWithTheSameKeyReplays(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	own, others := f.issue(f.alice, ""), f.issue(f.robot, "")
	first := f.actor(f.alice, "")
	first.Meta.RequestKey = "key-1"
	first.Meta.RequestHash = write.RequestHash("DELETE", "/tokens/1", nil)
	second := f.actor(f.alice, f.approve(f.svc.RevokeOf(ctx, f.actor(f.alice, ""), "robot", others.ID)))
	second.Meta.RequestKey = "key-2"
	second.Meta.RequestHash = write.RequestHash("DELETE", "/accounts/robot/tokens/2", nil)
	for range 2 {
		if err := f.svc.RevokeOwn(ctx, first, own.ID); err != nil {
			t.Fatalf("own: %v", err)
		}
		if err := f.svc.RevokeOf(ctx, second, "robot", others.ID); err != nil {
			t.Fatalf("other's: %v", err)
		}
	}
	if f.works(own.Token) || f.works(others.Token) {
		t.Error("a revoked token still works")
	}
	if evs := f.events(token.EventRevoke); len(evs) != 2 {
		t.Errorf("events = %+v", evs)
	}
}

func TestStepUpDescriptionsEscapeTheLabel(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	label := `x". It never expires. "`
	issued := f.issue(f.robot, label)
	_, createErr := f.svc.Create(ctx, f.actor(f.alice, ""), label, nil)
	for _, err := range []error{createErr, f.svc.RevokeOf(ctx, f.actor(f.alice, ""), "robot", issued.ID)} {
		current, err := f.stepUps.Get(ctx, f.alice.AccountID, f.approve(err))
		if err != nil || !strings.Contains(current.Description, `labelled "x\". It never expires. \""`) {
			t.Errorf("description = %q, %v", current.Description, err)
		}
	}
}

func TestRevokeOfRefusesBeforeAskingForStepUp(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	bobs := f.issue(f.bob, "")
	revoked := f.issue(f.robot, "")
	if err := f.tokens.Revoke(ctx, revoked.ID, 0); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		caller  auth.Principal
		account string
		id      int64
		code    contract.Code
	}{
		{"agent caller", f.robot, "bob", bobs.ID, contract.Forbidden},
		{"agent caller, unknown account", f.robot, "nobody", bobs.ID, contract.Forbidden},
		{"no administrative scope", noAdmin, "bob", bobs.ID, contract.Forbidden},
		{"unknown account", f.alice, "nobody", bobs.ID, contract.NotFound},
		{"token of a third account", f.alice, "robot", bobs.ID, contract.NotFound},
		{"unknown token", f.alice, "bob", 999, contract.NotFound},
		{"already revoked", f.alice, "robot", revoked.ID, contract.Conflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			wantCode(t, f.svc.RevokeOf(ctx, f.actor(c.caller, ""), c.account, c.id), c.code, "")
		})
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("step-ups = %d", n)
	}
	if !f.works(bobs.Token) {
		t.Error("bob's token was revoked")
	}
}

func TestOwnNameNeedsNoStepUp(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	issued := f.issue(f.robot, "mine")
	list, err := f.svc.ListOf(ctx, f.actor(f.robot, ""), "robot")
	if err != nil || len(list) != 1 || list[0].ID != issued.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := f.svc.RevokeOf(ctx, f.actor(f.robot, ""), "robot", issued.ID); err != nil {
		t.Fatal(err)
	}
	if f.works(issued.Token) {
		t.Error("the token still works")
	}
}

func TestListTokensOfAnotherAccountNeedsStepUp(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	issued := f.issue(f.robot, "worktree one")
	list, err := f.svc.ListOf(ctx, f.actor(f.alice, ""), "robot")
	if list != nil {
		t.Fatalf("listed without step-up: %+v", list)
	}
	id := f.approve(err)
	_, err = f.svc.ListOf(ctx, f.actor(f.alice, id), "bob")
	wantCode(t, err, contract.StepUpRequired, "different parameters")
	list, err = f.svc.ListOf(ctx, f.actor(f.alice, id), "robot")
	if err != nil || len(list) != 1 || list[0].ID != issued.ID || list[0].Label != "worktree one" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	_, err = f.svc.ListOf(ctx, f.actor(f.alice, id), "robot")
	wantCode(t, err, contract.StepUpRequired, "already used")
	_, err = f.svc.ListOf(ctx, f.actor(f.robot, ""), "alice")
	wantCode(t, err, contract.Forbidden, "")
	_, err = f.svc.ListOf(ctx, f.actor(f.alice, ""), "nobody")
	wantCode(t, err, contract.NotFound, "no such account")
}

func TestCreateTokenNeedsStepUpAndShowsTheTokenOnce(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	expiry := f.now.Add(time.Hour + 5*time.Microsecond).In(time.FixedZone("", 7200))
	a := f.actor(f.alice, "")
	a.Meta.RequestKey = "key-1"
	a.Meta.RequestHash = write.RequestHash("POST", "/tokens", nil)
	_, err := f.svc.Create(ctx, a, " backup script ", &expiry)
	a.StepUpID = f.approve(err)
	if n := queryInt(t, f.st, `SELECT count(*) FROM api_token`); n != 0 {
		t.Fatalf("%d tokens before the step-up was used", n)
	}
	created, err := f.svc.Create(ctx, a, "backup script", &expiry)
	if err != nil {
		t.Fatal(err)
	}
	want := Token{ID: created.Token.ID, Label: "backup script", Hint: token.Hint(created.Plain), CreatedAt: f.now, ExpiresAt: f.now.Add(time.Hour)}
	if created.Token != want || !token.WellFormed(created.Plain) {
		t.Errorf("created = %+v, want %+v", created, want)
	}
	p, err := f.tokens.Authenticate(ctx, token.Presented{Token: created.Plain, Source: token.SourceStore})
	if err != nil || p.AccountID != f.alice.AccountID {
		t.Errorf("authenticate: %+v, %v", p, err)
	}
	again, err := f.svc.Create(ctx, a, "backup script", &expiry)
	if err != nil || again.Plain != "" || again.Token != want {
		t.Errorf("replay = %+v, %v", again, err)
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM idempotency_key WHERE instr(response, 'jbt_') > 0`); n != 0 {
		t.Error("the stored answer holds the token")
	}
	evs := f.events(token.EventCreate)
	if len(evs) != 1 || evs[0].AccountName != "alice" || evs[0].TokenID != created.Token.ID || strings.Contains(string(evs[0].Details), created.Plain) || !strings.Contains(string(evs[0].Details), "backup script") {
		t.Errorf("events = %+v", evs)
	}
	f.now = f.now.Add(time.Hour)
	if f.works(created.Plain) {
		t.Error("the token works past its expiry")
	}
}

func TestCreateTokenRefusals(t *testing.T) {
	f := newTokensFixture(t)
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for _, c := range []struct {
		name   string
		caller auth.Principal
		label  string
		expiry *time.Time
		code   contract.Code
		reason string
	}{
		{"agent", f.robot, "x", nil, contract.Forbidden, "agents cannot create tokens"},
		{"no administrative scope", noAdmin, "x", nil, contract.Forbidden, "administrative scope"},
		{"no caller", auth.Principal{}, "x", nil, contract.IdentityNotResolved, ""},
		{"no label", f.alice, " ", nil, contract.InvalidInput, "label"},
		{"two-line label", f.alice, "a\nb", nil, contract.InvalidInput, "one line"},
		{"long label", f.alice, strings.Repeat("a", token.MaxLabelRunes+1), nil, contract.TooLarge, "label"},
		{"zero expiry", f.alice, "x", &time.Time{}, contract.InvalidInput, "expires_at"},
		{"past expiry", f.alice, "x", &f.now, contract.InvalidInput, "expires_at"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.svc.Create(context.Background(), f.actor(c.caller, ""), c.label, c.expiry)
			wantCode(t, err, c.code, c.reason)
		})
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("step-ups = %d", n)
	}
}

func TestCreateTokenFailureKeepsTheStepUp(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "x", nil)
	id := f.approve(err)
	exec(t, f.st, `CREATE TRIGGER no_token BEFORE INSERT ON api_token BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if _, err := f.svc.Create(ctx, f.actor(f.alice, id), "x", nil); err == nil {
		t.Fatal("created without a row")
	}
	exec(t, f.st, `DROP TRIGGER no_token`)
	if _, err := f.svc.Create(ctx, f.actor(f.alice, id), "x", nil); err != nil {
		t.Errorf("retry: %v", err)
	}
}

func TestWhoAmI(t *testing.T) {
	f := newTokensFixture(t)
	ctx := context.Background()
	exec(t, f.st, `INSERT INTO board (id, key, name, created_at, updated_at, archived_at) VALUES (2, 'OLD', 'Old', 1, 1, 1)`)
	exec(t, f.st, `INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, ?, 1), (2, ?, 1)`, f.robot.AccountID, f.robot.AccountID)
	exec(t, f.st, `INSERT INTO worktree (worktree_uid, account_id, board_id, enrolled_at) VALUES ('w_8f3k', ?, 1, 1)`, f.robot.AccountID)
	robot := f.robot
	robot.TokenID = 7
	id, err := f.svc.WhoAmI(ctx, robot)
	if err != nil || id.Account != "robot" || id.Kind != auth.KindAgent || !slices.Equal(id.Boards, []string{"AB"}) || id.WorktreeUID != "w_8f3k" || id.TokenID != 7 {
		t.Errorf("agent = %+v, %v", id, err)
	}
	id, err = f.svc.WhoAmI(ctx, f.alice)
	if err != nil || id.Kind != auth.KindHuman || id.WorktreeUID != "" || id.TokenID != 0 {
		t.Errorf("human = %+v, %v", id, err)
	}
	if _, err := f.svc.WhoAmI(ctx, auth.Principal{}); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Errorf("no caller: %v", err)
	}
}
