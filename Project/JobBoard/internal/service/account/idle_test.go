package account

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const fourteenDays = int64(14 * 24 * 60 * 60 * 1000)

type idleFixture struct {
	*tokensFixture
	accounts *Service
	idle     *Idle
	itime    int64
	tickets  int
}

func newIdleFixture(t *testing.T) *idleFixture {
	t.Helper()
	f := &idleFixture{tokensFixture: newTokensFixture(t), itime: fourteenDays}
	clock := func() time.Time { return f.now }
	pipeline := write.New(f.st, clock)
	f.accounts = New(f.st, pipeline, clock)
	f.idle = NewIdle(f.st, pipeline, f.stepUps, func() int64 { return f.itime })
	exec(t, f.st, `UPDATE account SET last_active_itime = ?`, fourteenDays)
	return f
}

func (f *idleFixture) agentAt(name string, lastActive int64) Account {
	f.t.Helper()
	a := agent(f.t, f.accounts, name)
	exec(f.t, f.st, `UPDATE account SET last_active_itime = ? WHERE id = ?`, lastActive, a.ID)
	return a
}

func (f *idleFixture) ticket(assignee Account) int64 {
	f.t.Helper()
	f.tickets++
	exec(f.t, f.st, `INSERT INTO ticket (id, board_id, number, title, rank, assignee_id, created_at, updated_at) VALUES (?1, 1, ?1, 'Work', 'a' || ?1, ?2, 1, 1)`, f.tickets, nullInt(assignee.ID))
	return int64(f.tickets)
}

func (f *idleFixture) set(key, value string) {
	f.t.Helper()
	exec(f.t, f.st, `INSERT INTO instance_setting (key, value, updated_at) VALUES (?1, ?2, 1) ON CONFLICT (key) DO UPDATE SET value = ?2`, key, value)
}

func (f *idleFixture) run(now int64) bool {
	f.t.Helper()
	more, err := f.idle.Run(context.Background(), now)
	if err != nil {
		f.t.Fatal(err)
	}
	return more
}

func (f *idleFixture) wantDisabled(id int64, want bool) {
	f.t.Helper()
	a, err := f.accounts.Get(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	if a.Disabled() != want {
		f.t.Errorf("%s disabled = %v, want %v", a.Name, a.Disabled(), want)
	}
}

func (f *idleFixture) actor(p auth.Principal, stepUpID string) stepup.Actor {
	return stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: "127.0.0.1"}
}

func (f *idleFixture) cleanUp(ids ...int64) (CleanUpResult, error) {
	f.t.Helper()
	_, err := f.idle.CleanUp(context.Background(), f.actor(f.alice, ""), ids)
	return f.idle.CleanUp(context.Background(), f.actor(f.alice, f.approve(err)), ids)
}

func TestIdleAgentIsDisabledBySystem(t *testing.T) {
	f := newIdleFixture(t)
	idle, busy := f.agentAt("claude@old", 5), f.agentAt("claude@new", 6)
	ticket := f.ticket(idle)
	issued := f.issue(auth.Principal{AccountID: idle.ID}, "worktree")

	f.run(fourteenDays + 4)
	f.wantDisabled(idle.ID, false)
	if f.run(fourteenDays + 5) {
		t.Error("a short batch reported more work")
	}
	f.wantDisabled(idle.ID, true)
	f.wantDisabled(busy.ID, false)

	got, err := f.accounts.Get(context.Background(), idle.ID)
	if err != nil || got.DisabledReason != "unused for 14 days" || got.DisabledBy != 0 || !got.DisabledAt.Equal(f.now) {
		t.Errorf("account = %+v, %v", got, err)
	}
	if f.works(issued.Token) {
		t.Error("the token of the disabled agent still works")
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM ticket WHERE id = ? AND assignee_id IS NULL AND updated_by IS NULL`, ticket); n != 1 {
		t.Error("the ticket is still assigned to the disabled agent")
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM activity WHERE action IN ('account.disable', 'ticket.assign') AND actor_id IS NULL AND interface = 'system'`); n != 2 {
		t.Errorf("system activity entries = %d, want 2", n)
	}
	events := f.events(EventDisable)
	if len(events) != 1 || events[0].AccountID != idle.ID || events[0].Interface != "system" || !strings.Contains(string(events[0].Details), "unused for 14 days") {
		t.Errorf("security events = %+v", events)
	}
	states, _ := securityFacts(t, f.st)
	if len(states) != 1 || states[0].AccountName != idle.Name || states[0].State != store.AccountDisabled {
		t.Errorf("account_state = %+v", states)
	}
	f.run(fourteenDays + 5)
	if n := len(f.events(EventDisable)); n != 1 {
		t.Errorf("disabled again: %d events", n)
	}
}

func TestIdleWritesSecurityStoreFirst(t *testing.T) {
	f := newIdleFixture(t)
	idle := f.agentAt("claude@old", 0)
	exec(t, f.st, `CREATE TRIGGER refuse BEFORE UPDATE OF state ON account BEGIN SELECT RAISE(ABORT, 'down'); END`)
	if _, err := f.idle.Run(context.Background(), fourteenDays); err == nil {
		t.Fatal("Run hid the failed write")
	}
	f.wantDisabled(idle.ID, false)
	if states, _ := securityFacts(t, f.st); len(states) != 1 || states[0].State != store.AccountDisabled {
		t.Errorf("account_state = %+v", states)
	}
}

func TestAgentHoldingWorkIsNeverDisabledAutomatically(t *testing.T) {
	f := newIdleFixture(t)
	claims, holds, reviews := f.agentAt("claims", 0), f.agentAt("holds", 0), f.agentAt("reviews", 0)
	claim := `INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (?, 1, ?, ?, 1, 1)`
	exec(t, f.st, claim, f.ticket(Account{}), claims.ID, "claim")
	exec(t, f.st, claim, f.ticket(Account{}), holds.ID, "review_hold")
	exec(t, f.st, `INSERT INTO review_claim (ticket_id, board_id, account_id, epoch, claimed_at) VALUES (?, 1, ?, 1, 1)`, f.ticket(Account{}), reviews.ID)

	f.run(fourteenDays)
	preview, err := f.idle.Preview(context.Background(), f.alice)
	if err != nil || len(preview.Accounts) != 0 {
		t.Errorf("preview = %+v, %v", preview, err)
	}
	for _, a := range []Account{claims, holds, reviews} {
		f.wantDisabled(a.ID, false)
		_, err := f.idle.CleanUp(context.Background(), f.actor(f.alice, ""), []int64{a.ID})
		wantCode(t, err, contract.Conflict, "unused")
	}
	exec(t, f.st, `DELETE FROM claim`)
	exec(t, f.st, `DELETE FROM review_claim`)
	f.run(fourteenDays)
	for _, a := range []Account{claims, holds, reviews} {
		f.wantDisabled(a.ID, true)
	}
}

func TestIdleHumansAreNeverDisabled(t *testing.T) {
	f := newIdleFixture(t)
	exec(t, f.st, `UPDATE account SET last_active_itime = 0 WHERE kind = 'human'`)
	f.run(10 * fourteenDays)
	f.wantDisabled(f.alice.AccountID, false)
	f.wantDisabled(f.bob.AccountID, false)
	_, err := f.idle.CleanUp(context.Background(), f.actor(f.alice, ""), []int64{f.bob.AccountID})
	wantCode(t, err, contract.Conflict, "unused")
}

func TestAnAgentThatWokeUpIsNotDisabled(t *testing.T) {
	f := newIdleFixture(t)
	idle := f.agentAt("claude@old", 1)
	if err := f.idle.disableUnused(context.Background(), idle.ID, fourteenDays); err != nil {
		t.Fatal(err)
	}
	f.wantDisabled(idle.ID, false)
	if n := len(f.events(EventDisable)); n != 0 {
		t.Errorf("%d security events for an agent that woke up", n)
	}
}

func TestIdleSettingsAreFollowed(t *testing.T) {
	f := newIdleFixture(t)
	idle := f.agentAt("claude@old", 0)
	day := fourteenDays / 14
	f.set("agent_idle_after_ms", fmt.Sprint(day))
	f.set("agent_idle_disable", "false")
	f.run(day)
	if err := f.idle.disableUnused(context.Background(), idle.ID, day); err != nil {
		t.Fatal(err)
	}
	f.wantDisabled(idle.ID, false)
	f.itime = day
	preview, err := f.idle.Preview(context.Background(), f.alice)
	if err != nil || len(preview.Accounts) != 1 || preview.Reason != "unused for 1 day" {
		t.Errorf("preview with the automatic clean-up off = %+v, %v", preview, err)
	}
	f.set("agent_idle_disable", "true")
	f.run(day - 1)
	f.wantDisabled(idle.ID, false)
	f.run(day)
	f.wantDisabled(idle.ID, true)
}

func TestIdleTimeStartsAtCreationAndAgainWhenReEnabled(t *testing.T) {
	f := newIdleFixture(t)
	exec(t, f.st, `UPDATE instance SET clock_itime = 1000`)
	unused := agent(t, f.accounts, "claude@never-called")
	if unused.LastActiveITime != 1000 || !unused.LastActiveAt.IsZero() {
		t.Fatalf("created = %+v", unused)
	}
	f.run(fourteenDays + 999)
	f.wantDisabled(unused.ID, false)
	f.run(fourteenDays + 1000)
	f.wantDisabled(unused.ID, true)

	exec(t, f.st, `UPDATE instance SET clock_itime = ?`, 2*fourteenDays)
	if err := f.accounts.Enable(context.Background(), unused.ID, humanMeta(f.alice.AccountID)); err != nil {
		t.Fatal(err)
	}
	f.run(3*fourteenDays - 1)
	f.wantDisabled(unused.ID, false)
	f.run(3 * fourteenDays)
	f.wantDisabled(unused.ID, true)
}

func TestIdleWorksInBatchesLongestUnusedFirst(t *testing.T) {
	f := newIdleFixture(t)
	f.itime = fourteenDays + 1000
	var all []Account
	for i := range IdleBatch + 1 {
		all = append(all, f.agentAt(fmt.Sprintf("agent-%d", i), int64(1000-i)))
	}
	exec(t, f.st, `UPDATE account SET last_active_itime = ? WHERE kind = 'human' OR id = ?`, f.itime, f.robot.AccountID)
	preview, err := f.idle.Preview(context.Background(), f.alice)
	if err != nil || len(preview.Accounts) != IdleBatch || !preview.More || preview.Accounts[0].ID != all[IdleBatch].ID {
		t.Fatalf("preview: %d accounts, more %v, %v", len(preview.Accounts), preview.More, err)
	}
	if !f.run(f.itime) {
		t.Error("a full batch did not report more work")
	}
	f.wantDisabled(all[0].ID, false)
	if n := queryInt(t, f.st, `SELECT count(*) FROM account WHERE state = 'disabled'`); n != IdleBatch {
		t.Errorf("disabled = %d, want %d", n, IdleBatch)
	}
	if f.run(f.itime) {
		t.Error("the last batch reported more work")
	}
	f.wantDisabled(all[0].ID, true)
}

func TestOneFailureDoesNotStopTheOtherIdleAgents(t *testing.T) {
	f := newIdleFixture(t)
	first, bad, last := f.agentAt("first", 1), f.agentAt("bad", 2), f.agentAt("last", 3)
	exec(t, f.st, `CREATE TRIGGER refuse BEFORE UPDATE OF state ON account WHEN OLD.name = 'bad' BEGIN SELECT RAISE(ABORT, 'down'); END`)
	if _, err := f.idle.Run(context.Background(), fourteenDays+3); err == nil {
		t.Error("Run hid the failure")
	}
	f.wantDisabled(first.ID, true)
	f.wantDisabled(bad.ID, false)
	f.wantDisabled(last.ID, true)
}

func TestCleanUpReadsTheInstanceClockBeforeTheTransaction(t *testing.T) {
	f := newIdleFixture(t)
	old := f.agentAt("claude@old", 0)
	f.idle.itime = func() int64 {
		if f.st.Task.Writer.Stats().InUse > 0 {
			t.Error("the instance clock was read while the writer was held")
		}
		return f.itime
	}
	if _, err := f.cleanUp(old.ID); err != nil {
		t.Fatal(err)
	}
	f.wantDisabled(old.ID, true)
}

func TestCleanUpDisablesThePreviewedAgentsThatStillQualify(t *testing.T) {
	f := newIdleFixture(t)
	ctx := context.Background()
	old, woke, unlisted := f.agentAt("claude@old", 0), f.agentAt("claude@woke", 0), f.agentAt("claude@unlisted", 0)
	ticket := f.ticket(old)
	preview, err := f.idle.Preview(ctx, f.alice)
	if err != nil || len(preview.Accounts) != 3 || preview.More || preview.Reason != "unused for 14 days" {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	f.wantDisabled(old.ID, false)

	caller := f.alice
	caller.TokenID = f.issue(f.alice, "cli").ID
	_, err = f.idle.CleanUp(ctx, f.actor(caller, ""), []int64{woke.ID, old.ID, old.ID})
	id := f.approve(err)
	pending, err := f.stepUps.Get(ctx, caller.AccountID, id)
	if err != nil || pending.Action != "account.cleanup" || !strings.Contains(pending.Description, "claude@old, claude@woke") || strings.Contains(pending.Description, "unlisted") {
		t.Errorf("step-up = %+v, %v", pending, err)
	}
	f.wantDisabled(old.ID, false)
	exec(t, f.st, `UPDATE account SET last_active_itime = ? WHERE id = ?`, f.itime, woke.ID)

	_, err = f.idle.CleanUp(ctx, f.actor(caller, id), []int64{old.ID, unlisted.ID})
	wantCode(t, err, contract.StepUpRequired, "different parameters")
	if n := len(f.events(EventDisable)); n != 0 {
		t.Errorf("a refused clean-up wrote %d security events", n)
	}
	got, err := f.idle.CleanUp(ctx, f.actor(caller, id), []int64{old.ID, woke.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Disabled) != 1 || got.Disabled[0] != (CleanedAccount{ID: old.ID, Name: old.Name}) || !slices.Equal(got.Skipped, []int64{woke.ID}) || got.Reason != "unused for 14 days" {
		t.Errorf("result = %+v", got)
	}
	f.wantDisabled(old.ID, true)
	f.wantDisabled(woke.ID, false)
	f.wantDisabled(unlisted.ID, false)

	if n := queryInt(t, f.st, `SELECT count(*) FROM account WHERE id = ? AND disabled_by = ?`, old.ID, caller.AccountID); n != 1 {
		t.Error("the account does not name the human who disabled it")
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM ticket WHERE id = ? AND assignee_id IS NULL AND updated_by = ?`, ticket, caller.AccountID); n != 1 {
		t.Error("the assignment was not cleared by the human")
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM activity WHERE action IN ('account.disable', 'ticket.assign') AND actor_id = ? AND token_id = ?`, caller.AccountID, caller.TokenID); n != 2 {
		t.Errorf("activity entries of the human = %d, want 2", n)
	}
	_, err = f.idle.CleanUp(ctx, f.actor(caller, id), []int64{old.ID, woke.ID})
	wantCode(t, err, contract.Conflict, "unused")
}

func TestCleanUpSecurityEventsSayWhoAndFromWhere(t *testing.T) {
	f := newIdleFixture(t)
	ctx := context.Background()
	byToken, bySession := f.agentAt("one", 0), f.agentAt("two", 0)
	token := f.alice
	token.TokenID = f.issue(f.alice, "cli").ID
	session := f.alice
	for _, c := range []struct {
		caller *auth.Principal
		target Account
	}{{&token, byToken}, {&session, bySession}} {
		_, err := f.idle.CleanUp(ctx, f.actor(*c.caller, ""), []int64{c.target.ID})
		id := f.approve(err)
		if c.caller == &session {
			session.SessionID = queryInt(t, f.st, `SELECT max(id) FROM web_session`)
		}
		if _, err := f.idle.CleanUp(ctx, f.actor(*c.caller, id), []int64{c.target.ID}); err != nil {
			t.Fatal(err)
		}
	}
	events := f.events(EventDisable)
	if len(events) != 2 {
		t.Fatalf("security events = %+v", events)
	}
	for i, want := range []struct {
		target    Account
		tokenID   int64
		sessionID int64
	}{{byToken, token.TokenID, 0}, {bySession, 0, session.SessionID}} {
		ev := events[i]
		if ev.AccountID != want.target.ID || ev.AccountName != want.target.Name || ev.TokenID != want.tokenID || ev.SessionID != want.sessionID || ev.SourceIP != "127.0.0.1" || ev.Interface != "api" || !ev.At.Equal(f.now) {
			t.Errorf("event %d = %+v, want %+v", i, ev, want)
		}
		var details map[string]string
		if err := json.Unmarshal(ev.Details, &details); err != nil || details["by"] != "alice" || details["kind"] != "agent" || details["reason"] != "unused for 14 days" {
			t.Errorf("event %d details = %s, %v", i, ev.Details, err)
		}
	}
}

func TestCleanUpRetriedWithTheSameKeyReplays(t *testing.T) {
	f := newIdleFixture(t)
	old := f.agentAt("claude@old", 0)
	_, err := f.idle.CleanUp(context.Background(), f.actor(f.alice, ""), []int64{old.ID})
	a := f.actor(f.alice, f.approve(err))
	a.Meta.RequestKey = "k1"
	a.Meta.RequestHash = write.RequestHash("POST", "/cleanup", nil)
	for range 2 {
		got, err := f.idle.CleanUp(context.Background(), a, []int64{old.ID})
		if err != nil || len(got.Disabled) != 1 || got.Disabled[0].ID != old.ID {
			t.Fatalf("clean-up = %+v, %v", got, err)
		}
	}
	if n := len(f.events(EventDisable)); n != 1 {
		t.Errorf("security events = %d, want 1", n)
	}
}

func TestCleanUpRefusals(t *testing.T) {
	f := newIdleFixture(t)
	ctx := context.Background()
	old := f.agentAt("claude@old", 0)
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for _, p := range []auth.Principal{f.robot, noAdmin} {
		_, err := f.idle.Preview(ctx, p)
		wantCode(t, err, contract.Forbidden, "")
		_, err = f.idle.CleanUp(ctx, f.actor(p, ""), []int64{old.ID})
		wantCode(t, err, contract.Forbidden, "")
	}
	tooMany := make([]int64, IdleBatch+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	for _, ids := range [][]int64{nil, tooMany, {0}, {-1, old.ID}} {
		_, err := f.idle.CleanUp(ctx, f.actor(f.alice, ""), ids)
		wantCode(t, err, contract.InvalidInput, "account_ids")
	}
	_, err := f.idle.CleanUp(ctx, f.actor(f.alice, ""), []int64{9999})
	wantCode(t, err, contract.Conflict, "unused")
	got, err := f.cleanUp(old.ID, 9999)
	if err != nil || len(got.Disabled) != 1 || !slices.Equal(got.Skipped, []int64{9999}) {
		t.Errorf("clean-up with an unknown ID = %+v, %v", got, err)
	}
}

func TestCleanUpDescriptionFitsAStepUp(t *testing.T) {
	plan := cleanUpPlan{reason: "unused for 14 days"}
	for range IdleBatch {
		plan.targets = append(plan.targets, Account{Name: strings.Repeat("é", 64)})
	}
	got := plan.describe()
	if len(got) > stepup.MaxDescriptionBytes || !strings.HasPrefix(got, "Disable 100 agent accounts, unused for 14 days.") || !strings.HasSuffix(got, " more") {
		t.Errorf("description of %d bytes: %s", len(got), got)
	}
}
