package board

import (
	"context"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newTriageFixture(t *testing.T) (*fixture, Board) {
	t.Helper()
	f := newFixture(t)
	b := f.create("GJ", "Board", "")
	if err := f.svc.AddMember(context.Background(), b.ID, f.robot.AccountID, write.Meta{}); err != nil {
		t.Fatal(err)
	}
	return f, b
}

func (f *fixture) triage(grant bool, account string) (TriageMember, error) {
	f.t.Helper()
	call := f.svc.RevokeTriage
	if grant {
		call = f.svc.GrantTriage
	}
	ctx := context.Background()
	_, err := call(ctx, f.actor(f.alice, ""), "GJ", account)
	if contract.CodeOf(err) != contract.StepUpRequired {
		return TriageMember{}, err
	}
	return call(ctx, f.actor(f.alice, f.approve(err)), "GJ", account)
}

func (f *fixture) hasTriage(boardID, accountID int64) bool {
	f.t.Helper()
	return f.count(`SELECT triage FROM board_member WHERE board_id = ? AND account_id = ?`, boardID, accountID) == 1
}

func (f *fixture) triageEvents() []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		for _, e := range all {
			if e.Event == ActionTriageGrant || e.Event == ActionTriageRevoke {
				out = append(out, e)
			}
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestTriageGrantAsksForAStepUpFirst(t *testing.T) {
	f, b := newTriageFixture(t)
	_, err := f.svc.GrantTriage(context.Background(), f.actor(f.alice, ""), "GJ", "robot")
	wantCode(t, err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	if n := f.count(`SELECT count(*) FROM step_up WHERE public_id = ? AND action = 'triage.grant' AND params = '{"account":"robot","board":"GJ"}'`, d.StepUpID); n != 1 {
		t.Error("the step-up does not hold the exact action and parameters")
	}
	_, err = f.svc.GrantTriage(context.Background(), f.actor(f.alice, d.StepUpID), "GJ", "robot")
	wantCode(t, err, contract.StepUpRequired)
	if f.hasTriage(b.ID, f.robot.AccountID) || len(f.triageEvents()) != 0 {
		t.Error("triage granted without an approved step-up")
	}
}

func TestTriageGrantAndRevokeAreRecorded(t *testing.T) {
	f, b := newTriageFixture(t)
	other := f.create("XY", "Other", "")
	if err := f.svc.AddMember(context.Background(), other.ID, f.robot.AccountID, write.Meta{}); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		grant  bool
		action string
	}{{true, "triage.grant"}, {false, "triage.revoke"}} {
		m, err := f.triage(c.grant, "robot")
		if err != nil {
			t.Fatalf("%s: %v", c.action, err)
		}
		if m != (TriageMember{Board: "GJ", Account: "robot", Triage: c.grant}) || f.hasTriage(b.ID, f.robot.AccountID) != c.grant {
			t.Errorf("%s: member = %+v", c.action, m)
		}
		if f.hasTriage(other.ID, f.robot.AccountID) {
			t.Errorf("%s changed another board", c.action)
		}
		events := f.triageEvents()
		if len(events) != i+1 {
			t.Fatalf("%s: %d security events, want %d", c.action, len(events), i+1)
		}
		e := events[i]
		if e.Event != c.action || e.AccountID != f.alice.AccountID || e.AccountName != "alice" || e.BoardKey != "GJ" || e.Interface != "api" || !e.At.Equal(start) {
			t.Errorf("security event = %+v", e)
		}
		if got := string(e.Details); got != `{"account":"robot","account_id":4}` {
			t.Errorf("details = %s", got)
		}
		if n := f.count(`SELECT count(*) FROM activity WHERE board_id = ? AND action = ? AND actor_id = ?`, b.ID, c.action, f.alice.AccountID); n != 1 {
			t.Errorf("%s: %d activity entries, want 1", c.action, n)
		}
		if n := f.count(`SELECT count(*) FROM board_event WHERE board_id = ? AND change LIKE '%"member"%'`, b.ID); n != int64(i+1) {
			t.Errorf("%s: %d live events, want %d", c.action, n, i+1)
		}
	}
}

func TestTriageStepUpFitsOnlyItsOwnCall(t *testing.T) {
	f, b := newTriageFixture(t)
	ctx := context.Background()
	helper := f.account("helper", "agent", "active")
	if err := f.svc.AddMember(ctx, b.ID, helper, write.Meta{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.triage(true, "helper"); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.GrantTriage(ctx, f.actor(f.alice, ""), "GJ", "robot")
	id := f.approve(err)
	_, err = f.svc.RevokeTriage(ctx, f.actor(f.alice, id), "GJ", "helper")
	wantCode(t, err, contract.StepUpRequired)
	_, err = f.svc.GrantTriage(ctx, f.actor(f.bob, id), "GJ", "robot")
	wantCode(t, err, contract.StepUpRequired)
	if f.stepUpUsed(id) {
		t.Fatal("a refused call used the step-up")
	}
	if _, err := f.svc.GrantTriage(ctx, f.actor(f.alice, id), "GJ", "robot"); err != nil {
		t.Fatal(err)
	}
	if !f.stepUpUsed(id) {
		t.Error("the step-up was not used")
	}
}

func TestTriageRefusals(t *testing.T) {
	f, _ := newTriageFixture(t)
	f.account("stranger", "agent", "active")
	ctx := context.Background()
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for name, c := range map[string]struct {
		by      auth.Principal
		board   string
		account string
		code    contract.Code
	}{
		"agent":             {f.robot, "GJ", "robot", contract.Forbidden},
		"no admin scope":    {noAdmin, "GJ", "robot", contract.Forbidden},
		"no identity":       {auth.Principal{}, "GJ", "robot", contract.IdentityNotResolved},
		"human target":      {f.alice, "GJ", "bob", contract.InvalidInput},
		"agent not member":  {f.alice, "GJ", "stranger", contract.NotFound},
		"unknown account":   {f.alice, "GJ", "nobody", contract.NotFound},
		"unknown board":     {f.alice, "NO", "robot", contract.NotFound},
		"revoke ungranted":  {f.alice, "GJ", "robot", contract.Conflict},
		"revoke from human": {f.alice, "GJ", "alice", contract.InvalidInput},
	} {
		_, err := f.svc.RevokeTriage(ctx, f.actor(c.by, ""), c.board, c.account)
		if got := contract.CodeOf(err); got != c.code {
			t.Errorf("%s: revoke = %v (%s), want %s", name, err, got, c.code)
		}
		if name == "revoke ungranted" {
			continue
		}
		_, err = f.svc.GrantTriage(ctx, f.actor(c.by, ""), c.board, c.account)
		if got := contract.CodeOf(err); got != c.code {
			t.Errorf("%s: grant = %v (%s), want %s", name, err, got, c.code)
		}
	}
	if n := f.count(`SELECT count(*) FROM step_up WHERE action LIKE 'triage.%'`); n != 0 {
		t.Errorf("%d step-ups recorded for refused calls", n)
	}
	if _, err := f.triage(true, "robot"); err != nil {
		t.Fatal(err)
	}
	_, err := f.triage(true, "robot")
	wantCode(t, err, contract.Conflict)
}

func TestTriageIsNotChangedWhenTheSecurityLogRefuses(t *testing.T) {
	f, b := newTriageFixture(t)
	_, err := f.svc.GrantTriage(context.Background(), f.actor(f.alice, ""), "GJ", "robot")
	id := f.approve(err)
	if _, err := f.st.Security.Writer.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON security_event BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GrantTriage(context.Background(), f.actor(f.alice, id), "GJ", "robot"); err == nil {
		t.Fatal("granted without a security event")
	}
	if f.hasTriage(b.ID, f.robot.AccountID) || f.stepUpUsed(id) {
		t.Error("a failed grant left a change behind")
	}
}

func TestAdminChangesRecordTheSessionAndNetworkSource(t *testing.T) {
	f, b := newTriageFixture(t)
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at) VALUES (?, randomblob(32), 1, 1, 2)`, f.alice.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	f.alice.SessionID = session
	ctx := context.Background()
	call := func(change func(a Actor) error) {
		t.Helper()
		a := f.actor(f.alice, "")
		a.SourceIP = "192.0.2.7"
		a.StepUpID = f.approve(change(a))
		if err := change(a); err != nil {
			t.Fatal(err)
		}
	}
	call(func(a Actor) error { _, err := f.svc.GrantTriage(ctx, a, "GJ", "robot"); return err })
	call(func(a Actor) error { _, err := f.svc.RevokeTriage(ctx, a, "GJ", "robot"); return err })
	call(func(a Actor) error { _, err := f.svc.Archive(ctx, a, "GJ"); return err })
	events := f.triageEvents()
	if len(events) != 2 {
		t.Fatalf("%d security events, want 2", len(events))
	}
	for _, e := range events {
		if e.SessionID != session || e.SourceIP != "192.0.2.7" {
			t.Errorf("%s: session = %d, source = %q", e.Event, e.SessionID, e.SourceIP)
		}
	}
	for _, action := range []string{ActionTriageGrant, ActionTriageRevoke, ActionArchive} {
		if n := f.count(`SELECT count(*) FROM activity WHERE board_id = ? AND action = ? AND session_id = ?`, b.ID, action, session); n != 1 {
			t.Errorf("%s: %d activity entries with the session, want 1", action, n)
		}
	}
}

func TestAgentsOfABoard(t *testing.T) {
	f, b := newTriageFixture(t)
	ctx := context.Background()
	if _, err := f.triage(true, "robot"); err != nil {
		t.Fatal(err)
	}
	agents, more, err := f.svc.Agents(ctx, f.alice, "GJ", "", 1)
	if err != nil || more || len(agents) != 1 || agents[0] != (TriageMember{Board: b.Key, Account: "robot", Triage: true}) {
		t.Fatalf("agents %v more %v: %v", agents, more, err)
	}
	if agents, more, err := f.svc.Agents(ctx, f.alice, "GJ", "", 0); err != nil || !more || len(agents) != 0 {
		t.Errorf("a full page: %v more %v: %v", agents, more, err)
	}
	if agents, _, err := f.svc.Agents(ctx, f.alice, "GJ", "robot", 1); err != nil || len(agents) != 0 {
		t.Errorf("after the last one: %v: %v", agents, err)
	}
	_, _, err = f.svc.Agents(ctx, f.robot, "GJ", "", 1)
	wantCode(t, err, contract.Forbidden)
	_, _, err = f.svc.Agents(ctx, f.alice, "NOPE", "", 1)
	wantCode(t, err, contract.NotFound)
	if _, err := f.st.Task.Writer.ExecContext(ctx, `UPDATE account SET state = 'disabled', disabled_at = 1 WHERE name = 'robot'`); err != nil {
		t.Fatal(err)
	}
	if agents, _, err := f.svc.Agents(ctx, f.alice, "GJ", "", 1); err != nil || len(agents) != 0 {
		t.Errorf("a disabled agent is listed: %v: %v", agents, err)
	}
}
