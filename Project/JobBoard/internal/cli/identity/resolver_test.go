package identity

import (
	"context"
	"errors"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

var errBroken = errors.New("broken")

type fakeWorktree struct {
	record              Record
	readErr, reserveErr error
	saveErr             error
	onReserve           func()
	reserved, released  int
}

func (*fakeWorktree) Folder() string { return "feat-login" }

func (w *fakeWorktree) Read(context.Context) (Record, error) { return w.record, w.readErr }

func (w *fakeWorktree) Reserve(context.Context) (func() error, error) {
	w.reserved++
	if w.onReserve != nil {
		w.onReserve()
	}
	return func() error { w.released++; return nil }, w.reserveErr
}

func (w *fakeWorktree) Save(_ context.Context, record Record) error {
	if w.saveErr == nil {
		w.record = record
	}
	return w.saveErr
}

type brokenStore struct {
	credstore.Store
	get, set error
}

func (s brokenStore) Get(service, key string) (string, error) {
	if s.get != nil {
		return "", s.get
	}
	return s.Store.Get(service, key)
}

func (s brokenStore) Set(service, key, secret string) error {
	if s.set != nil {
		return s.set
	}
	return s.Store.Set(service, key, secret)
}

type fixture struct {
	*Resolver
	t        *testing.T
	creds    *credstore.Memory
	wt       *fakeWorktree
	terminal bool
	requests []client.Enrollment
	refusal  error
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, creds: credstore.NewMemory(), wt: &fakeWorktree{}}
	f.Resolver = &Resolver{
		Instance:    client.Instance{UID: "u1"},
		Env:         map[string]string{},
		Worktree:    f.wt,
		Interactive: func() bool { return f.terminal },
		OpenCreds:   func() (credstore.Store, error) { return f.creds, nil },
		Board:       func() (string, error) { return "GJ", nil },
		Enroll: func(_ context.Context, e client.Enrollment) (client.Enrolled, error) {
			f.requests = append(f.requests, e)
			return client.Enrolled{Account: "a", WorktreeUID: "w_new", Token: "jbt_new"}, f.refusal
		},
	}
	return f
}

func (f *fixture) store(key, secret string) {
	f.t.Helper()
	if err := f.creds.Set(credstore.Service, key, secret); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) stored(key string) string {
	secret, _ := f.creds.Get(credstore.Service, key)
	return secret
}

func (f *fixture) want(want Identity) {
	f.t.Helper()
	if who, err := f.Resolve(f.t.Context()); err != nil || who != want {
		f.t.Errorf("identity = %+v, %v; want %+v", who, err, want)
	}
}

func (f *fixture) refused(code contract.Code) {
	f.t.Helper()
	if who, err := f.Resolve(f.t.Context()); contract.CodeOf(err) != code || who != (Identity{}) {
		f.t.Errorf("identity = %+v, %v; want %s", who, err, code)
	}
}

var (
	human    = Identity{Token: "jbt_human", Source: client.TokenFromStore}
	oldAgent = Identity{Token: "jbt_old", Source: client.TokenFromStore, WorktreeID: "w_old"}
	newAgent = Identity{Token: "jbt_new", Source: client.TokenFromStore, WorktreeID: "w_new"}
)

func (f *fixture) everything() {
	f.terminal = true
	f.store(credstore.HumanKey("u1"), human.Token)
	f.store(credstore.WorktreeKey("w_old"), oldAgent.Token)
	f.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	f.wt.record = Record{WorktreeID: "w_old", InstanceUID: "u1"}
	f.Env[AgentEnv] = "robot"
	f.Env[TokenEnv] = "from-env"
	f.TokenGiven, f.TokenOption = true, "from-flag"
}

func TestOrderOfTheRules(t *testing.T) {
	f := newFixture(t)
	f.everything()
	f.want(Identity{Token: "from-flag", Source: client.TokenFromFlag})
	f.TokenOption = ""
	f.refused(contract.IdentityNotResolved)
	f.TokenGiven = false
	f.want(Identity{Token: "from-env", Source: client.TokenFromEnv})
	delete(f.Env, TokenEnv)
	f.want(oldAgent)
	f.wt.record = Record{}
	f.want(newAgent)
	f.wt.record = Record{}
	delete(f.Env, AgentEnv)
	f.want(human)
	f.terminal = false
	f.refused(contract.IdentityNotResolved)
	if len(f.requests) != 1 {
		t.Errorf("enrolled %d times, want once", len(f.requests))
	}
}

func TestCurrentNeverEnrolls(t *testing.T) {
	f := newFixture(t)
	f.everything()
	f.TokenGiven = false
	delete(f.Env, TokenEnv)
	if who, err := f.Current(t.Context()); err != nil || who != oldAgent {
		t.Errorf("enrolled worktree = %+v, %v", who, err)
	}
	for _, record := range []Record{{}, {WorktreeID: "w_lost", InstanceUID: "u1"}} {
		f.wt.record = record
		if who, err := f.Current(t.Context()); contract.CodeOf(err) != contract.NotEnrolled || who != (Identity{}) {
			t.Errorf("record %+v = %+v, %v; want not_enrolled", record, who, err)
		}
	}
	f.wt.record = Record{}
	delete(f.Env, AgentEnv)
	if who, err := f.Current(t.Context()); err != nil || who != human {
		t.Errorf("human = %+v, %v", who, err)
	}
	if len(f.requests) != 0 || f.wt.reserved != 0 {
		t.Errorf("enrolled %d times and reserved %d times", len(f.requests), f.wt.reserved)
	}
}

func TestAgentSignsNeverFallBackToTheHuman(t *testing.T) {
	for _, sign := range []string{AgentEnv, "CLAUDECODE", "CODEX_HOME", "GEMINI_CLI"} {
		f := newFixture(t)
		f.terminal = true
		f.store(credstore.HumanKey("u1"), human.Token)
		f.want(human)
		f.Env[sign] = "1"
		f.refused(contract.NotEnrolled)
		if f.wt.reserved != 0 {
			t.Errorf("%s: changed the worktree without a credential", sign)
		}
	}
}

func TestEnrollmentRequest(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want client.Enrollment
	}{
		{map[string]string{"CLAUDECODE": "1"}, client.Enrollment{Credential: "jbe_1", ProductKey: "claude", WorktreeFolder: "feat-login"}},
		{map[string]string{AgentEnv: "robot"}, client.Enrollment{Credential: "jbe_1", AgentName: "robot", WorktreeFolder: "feat-login"}},
		{map[string]string{AgentEnv: "robot", "CLAUDECODE": "1"}, client.Enrollment{Credential: "jbe_1", AgentName: "robot", ProductKey: "claude", WorktreeFolder: "feat-login"}},
	} {
		f := newFixture(t)
		f.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
		f.Env = tc.env
		f.want(newAgent)
		f.want(newAgent)
		if len(f.requests) != 1 || f.requests[0] != tc.want {
			t.Errorf("requests = %+v, want one %+v", f.requests, tc.want)
		}
		if f.wt.record != (Record{WorktreeID: "w_new", InstanceUID: "u1"}) || f.stored(credstore.WorktreeKey("w_new")) != "jbt_new" || f.wt.released != 1 {
			t.Errorf("saved %+v, released %d", f.wt.record, f.wt.released)
		}
	}
}

func TestFailsClosed(t *testing.T) {
	agent := func(f *fixture) {
		f.Env[AgentEnv] = "robot"
		f.wt.record = Record{}
	}
	for name, tc := range map[string]struct {
		change func(*fixture)
		code   contract.Code
	}{
		"nobody is signed in":               {func(f *fixture) { f.wt.record = Record{}; f.store(credstore.HumanKey("u1"), "") }, contract.IdentityNotResolved},
		"worktree settings unreadable":      {func(f *fixture) { f.wt.readErr = errBroken }, contract.IdentityNotResolved},
		"credential store closed":           {func(f *fixture) { f.OpenCreds = func() (credstore.Store, error) { return nil, errBroken } }, contract.IdentityNotResolved},
		"agent token unreadable":            {func(f *fixture) { f.OpenCreds = broken(f, errBroken, nil) }, contract.IdentityNotResolved},
		"human token unreadable":            {func(f *fixture) { f.wt.record = Record{}; f.OpenCreds = broken(f, errBroken, nil) }, contract.IdentityNotResolved},
		"agent of another instance":         {func(f *fixture) { f.wt.record.InstanceUID = "u2" }, contract.IdentityNotResolved},
		"token lost and no credential":      {func(f *fixture) { f.wt.record.WorktreeID = "w_lost"; f.store(credstore.EnrollKey("u1", "GJ"), "") }, contract.NotEnrolled},
		"agent outside a git worktree":      {func(f *fixture) { agent(f); f.Worktree = nil }, contract.NotEnrolled},
		"agent without a board":             {func(f *fixture) { agent(f); f.Board = func() (string, error) { return "", errBroken } }, contract.NotEnrolled},
		"credential of another board":       {func(f *fixture) { agent(f); f.Board = func() (string, error) { return "XY", nil } }, contract.NotEnrolled},
		"credential refused":                {func(f *fixture) { agent(f); f.refusal = notEnrolled("expired", nil) }, contract.NotEnrolled},
		"worktree settings not preparable":  {func(f *fixture) { agent(f); f.wt.reserveErr = errBroken }, contract.IdentityNotResolved},
		"new token cannot be stored":        {func(f *fixture) { agent(f); f.OpenCreds = broken(f, nil, errBroken) }, contract.IdentityNotResolved},
		"new worktree ID cannot be written": {func(f *fixture) { agent(f); f.wt.saveErr = errBroken }, contract.IdentityNotResolved},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.everything()
			f.TokenGiven = false
			f.Env = map[string]string{}
			tc.change(f)
			f.refused(tc.code)
			if f.stored(credstore.WorktreeKey("w_new")) != "" {
				t.Error("a failed enrollment left its token behind")
			}
		})
	}
}

func broken(f *fixture, get, set error) func() (credstore.Store, error) {
	return func() (credstore.Store, error) { return brokenStore{f.creds, get, set}, nil }
}

func TestBoardKeyInAnyCase(t *testing.T) {
	f := newFixture(t)
	f.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	f.Env[AgentEnv] = "robot"
	f.Board = func() (string, error) { return " gj ", nil }
	f.want(newAgent)
}

func TestLostTokenEnrollsAgain(t *testing.T) {
	f := newFixture(t)
	f.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	f.wt.record = Record{WorktreeID: "w_lost", InstanceUID: "u1"}
	f.want(newAgent)
}

func TestHumanWorksOutsideAGitWorktree(t *testing.T) {
	f := newFixture(t)
	f.Worktree = nil
	f.terminal = true
	f.store(credstore.HumanKey("u1"), human.Token)
	f.want(human)
}

func TestParallelCallsShareOneEnrollment(t *testing.T) {
	f := newFixture(t)
	f.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	f.Env[AgentEnv] = "robot"
	f.wt.onReserve = func() {
		f.wt.record = Record{WorktreeID: "w_old", InstanceUID: "u1"}
		f.store(credstore.WorktreeKey("w_old"), oldAgent.Token)
	}
	f.want(oldAgent)
	if len(f.requests) != 0 || f.wt.released != 1 {
		t.Errorf("requests %+v, released %d", f.requests, f.wt.released)
	}
}

func TestRenew(t *testing.T) {
	f := newFixture(t)
	f.everything()
	f.store(credstore.EnrollKey("u1", "GJ"), "")
	if who, err := f.Renew(t.Context(), "w_old"); err != nil || who != (Identity{}) || len(f.requests) != 0 {
		t.Errorf("without a credential: %+v, %v", who, err)
	}
	f.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	if who, err := f.Renew(t.Context(), "w_old"); err != nil || who != newAgent {
		t.Errorf("renewed %+v, %v", who, err)
	}
	if f.stored(credstore.WorktreeKey("w_old")) != "" {
		t.Error("the disabled account's token is still stored")
	}
	if who, err := f.Renew(t.Context(), "w_old"); err != nil || who != newAgent || len(f.requests) != 1 {
		t.Errorf("already renewed by another call: %+v, %v after %d enrollments", who, err, len(f.requests))
	}
	f.refusal = notEnrolled("expired", nil)
	if who, err := f.Renew(t.Context(), "w_new"); contract.CodeOf(err) != contract.NotEnrolled || who != (Identity{}) {
		t.Errorf("credential refused: %+v, %v", who, err)
	}
}

func TestInteractiveHuman(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*fixture)
		want   bool
	}{
		"human in a terminal": {func(*fixture) {}, true},
		"no worktree":         {func(f *fixture) { f.Worktree = nil }, true},
		"no terminal":         {func(f *fixture) { f.terminal = false }, false},
		"token option":        {func(f *fixture) { f.TokenGiven = true }, false},
		"token variable":      {func(f *fixture) { f.Env[TokenEnv] = "x" }, false},
		"agent name":          {func(f *fixture) { f.Env[AgentEnv] = "robot" }, false},
		"agent product":       {func(f *fixture) { f.Env["CLAUDECODE"] = "1" }, false},
		"agent's worktree":    {func(f *fixture) { f.wt.record.WorktreeID = "w_old" }, false},
	} {
		f := newFixture(t)
		f.terminal = true
		tc.change(f)
		if got, err := f.InteractiveHuman(t.Context()); got != tc.want || err != nil {
			t.Errorf("%s: %v, %v; want %v", name, got, err, tc.want)
		}
	}
	f := newFixture(t)
	f.terminal, f.wt.readErr = true, errBroken
	if got, err := f.InteractiveHuman(t.Context()); got || contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Errorf("unreadable settings: %v, %v; want identity_not_resolved", got, err)
	}
}
