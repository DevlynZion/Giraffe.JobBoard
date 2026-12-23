package account

import (
	"context"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newAdminFixture(t *testing.T) (*idleFixture, *Admin) {
	t.Helper()
	f := newIdleFixture(t)
	return f, NewAdmin(f.st, f.idle.pipeline, f.stepUps)
}

func (f *idleFixture) admin(p auth.Principal, stepUpID string) stepup.Actor {
	return stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: "127.0.0.1"}
}

func (f *idleFixture) described(id string) string {
	f.t.Helper()
	pending, err := f.stepUps.Get(context.Background(), f.alice.AccountID, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return pending.Description
}

func TestAdminDisablesAndEnablesWithStepUp(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	ticket := f.ticket(Account{ID: f.robot.AccountID})
	worktree := f.issue(f.robot, "")

	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "robot", " worktree is gone ")
	id := f.approve(err)
	if got := f.described(id); got != "Disable robot (agent). Its tokens stop working at once and its tickets lose the assignment; its history is kept. Reason: worktree is gone" {
		t.Errorf("description = %q", got)
	}
	f.wantDisabled(f.robot.AccountID, false)
	_, err = svc.Disable(ctx, f.admin(f.alice, id), "robot", "another reason")
	wantCode(t, err, contract.StepUpRequired, "different parameters")
	got, err := svc.Disable(ctx, f.admin(f.alice, id), "robot", "worktree is gone")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Disabled() || got.DisabledByName != "alice" || got.DisabledReason != "worktree is gone" || f.works(worktree.Token) {
		t.Errorf("disabled = %+v", got)
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM ticket WHERE id = ? AND assignee_id IS NULL`, ticket); n != 1 {
		t.Error("the ticket kept its assignee")
	}
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "robot", "")
	wantCode(t, err, contract.Conflict, "already disabled")

	_, err = svc.Enable(ctx, f.admin(f.alice, ""), "robot")
	id = f.approve(err)
	if got := f.described(id); !strings.HasPrefix(got, "Enable robot (agent) again.") {
		t.Errorf("description = %q", got)
	}
	got, err = svc.Enable(ctx, f.admin(f.alice, id), "robot")
	if err != nil {
		t.Fatal(err)
	}
	if got.Disabled() || got.DisabledByName != "" || !f.works(worktree.Token) {
		t.Errorf("enabled = %+v", got)
	}
	_, err = svc.Enable(ctx, f.admin(f.alice, ""), "robot")
	wantCode(t, err, contract.Conflict, "already active")

	for event, state := range map[string]string{EventDisable: `"reason":"worktree is gone"`, EventEnable: `"by":"alice"`} {
		evs := f.events(event)
		if len(evs) != 1 || evs[0].AccountName != "robot" || evs[0].SourceIP != "127.0.0.1" || evs[0].Interface != "api" || !strings.Contains(string(evs[0].Details), state) {
			t.Errorf("%s = %+v", event, evs)
		}
	}
}

func TestAdminKeepsTheLastActiveHuman(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "bob", "")
	bob := f.approve(err)
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "alice", "")
	alice := f.approve(err)
	if _, err := svc.Disable(ctx, f.admin(f.alice, bob), "bob", ""); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Disable(ctx, f.admin(f.alice, alice), "alice", "")
	wantCode(t, err, contract.Forbidden, "last active human")
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "alice", "")
	wantCode(t, err, contract.Forbidden, "last active human")
	f.wantDisabled(f.alice.AccountID, false)
	if n := len(f.events(EventDisable)); n != 1 {
		t.Errorf("security events = %d, want only bob's", n)
	}
}

func TestAdminRefusals(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for name, p := range map[string]auth.Principal{"agent": f.robot, "token without administrative scope": noAdmin} {
		_, err := svc.List(ctx, p, false)
		wantCode(t, err, contract.Forbidden, "")
		_, err = svc.Disable(ctx, f.admin(p, ""), "bob", "")
		wantCode(t, err, contract.Forbidden, "")
		_, err = svc.Enable(ctx, f.admin(p, ""), "bob")
		if contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s enables: %v", name, err)
		}
	}
	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "nobody", "")
	wantCode(t, err, contract.NotFound, "no such account")
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "bob", "two\nlines")
	wantCode(t, err, contract.InvalidInput, "one line")
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "bob", strings.Repeat("x", MaxReasonRunes+1))
	wantCode(t, err, contract.TooLarge, "at most 200")
	if n := queryInt(t, f.st, `SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("refused calls asked for %d step-ups", n)
	}
}

func TestAFailedDisableLeavesNoSecurityEvent(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "robot", "")
	id := f.approve(err)
	exec(t, f.st, `CREATE TRIGGER refuse BEFORE UPDATE OF state ON account BEGIN SELECT RAISE(ABORT, 'down'); END`)
	if _, err := svc.Disable(ctx, f.admin(f.alice, id), "robot", ""); err == nil {
		t.Fatal("the failure was hidden")
	}
	if n := len(f.events(EventDisable)); n != 0 {
		t.Errorf("security events = %d", n)
	}
	exec(t, f.st, `DROP TRIGGER refuse`)
	if _, err := svc.Disable(ctx, f.admin(f.alice, id), "robot", ""); err != nil {
		t.Errorf("the step-up was used up by the failure: %v", err)
	}
}

func TestAdminList(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	if err := f.accounts.Disable(ctx, f.robot.AccountID, humanMeta(f.bob.AccountID), "gone"); err != nil {
		t.Fatal(err)
	}
	auto := agent(t, f.accounts, "claude@old")
	if err := f.accounts.Disable(ctx, auto.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	summary := func(includeDisabled bool) string {
		t.Helper()
		listed, err := svc.List(ctx, f.alice, includeDisabled)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range listed {
			text := a.Label()
			if a.State == store.AccountDisabled {
				text += " disabled by " + a.DisabledByName + ": " + a.DisabledReason
			}
			out = append(out, text)
		}
		return strings.Join(out, "; ")
	}
	if got := summary(false); got != "alice (human); bob (human)" {
		t.Errorf("active = %s", got)
	}
	if got := summary(true); got != "alice (human); bob (human); claude@old (agent) disabled by : unused for 14 days; robot (agent) disabled by bob: gone" {
		t.Errorf("all = %s", got)
	}
}
