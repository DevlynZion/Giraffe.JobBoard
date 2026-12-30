package settings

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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type adminFixture struct {
	t       *testing.T
	svc     *Service
	st      *store.Store
	stepUps *stepup.Service
	board   int64
	alice   auth.Principal
	robot   auth.Principal
}

func newAdminFixture(t *testing.T) *adminFixture {
	t.Helper()
	s, st := openService(t)
	setInstanceProfile(t, st, profileSolo)
	f := &adminFixture{t: t, svc: s, st: st, stepUps: stepup.New(st), board: addBoard(t, st, "ABC")}
	f.stepUps.Now = func() time.Time { return now }
	s.ConfirmWith(f.stepUps)
	addBoard(t, st, "XYZ")
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (8, 'robot', 'robot', 'agent', 1)`)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?, 7, 1), (?, 8, 1)`, f.board, f.board)
	f.exec(`INSERT INTO api_token (id, account_id, token_hash, hint, created_at) VALUES (21, 7, x'01', 'abcd', 1)`)
	session := f.session()
	f.alice = auth.Principal{AccountID: 7, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull, TokenID: 21, SessionID: session}
	f.robot = auth.Principal{AccountID: 8, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	return f
}

func (f *adminFixture) exec(query string, args ...any) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(query, args...)
	if err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *adminFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *adminFixture) session() int64 {
	return f.exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (7, randomblob(32), 1, ?, ?, ?)`,
		now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
}

type adminCall func(a stepup.Actor) (Value, error)

func (f *adminFixture) setBoard(key, value string) adminCall {
	return func(a stepup.Actor) (Value, error) {
		return f.svc.SetBoard(context.Background(), a, "ABC", key, json.RawMessage(value))
	}
}

func (f *adminFixture) setInstance(key, value string) adminCall {
	return func(a stepup.Actor) (Value, error) {
		return f.svc.SetInstance(context.Background(), a, key, json.RawMessage(value))
	}
}

func (f *adminFixture) remove(key string) adminCall {
	return func(a stepup.Actor) (Value, error) { return f.svc.RemoveBoard(context.Background(), a, "ABC", key) }
}

func (f *adminFixture) actor(p auth.Principal, stepUpID string) stepup.Actor {
	return stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: "192.0.2.7"}
}

func (f *adminFixture) approve(err error) string {
	f.t.Helper()
	wantCode(f.t, err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, f.session()); err != nil {
		f.t.Fatalf("Approve: %v", err)
	}
	return d.StepUpID
}

func (f *adminFixture) confirmed(call adminCall) (Value, error) {
	f.t.Helper()
	_, err := call(f.actor(f.alice, ""))
	return call(f.actor(f.alice, f.approve(err)))
}

func (f *adminFixture) must(call adminCall) Value {
	f.t.Helper()
	v, err := f.confirmed(call)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *adminFixture) policyEvents() []store.SecurityEvent {
	f.t.Helper()
	events := securityEvents(f.t, f.st)
	return slices.DeleteFunc(events, func(e store.SecurityEvent) bool { return e.Event != EventPolicyChange })
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); err == nil || got != code {
		t.Fatalf("error = %v (%s), want %s", err, got, code)
	}
}

func wantValue(t *testing.T, got Value, key, value string, source Source) {
	t.Helper()
	if got.Key != key || string(got.Value) != value || got.Source != source {
		t.Errorf("value = %s %s from %s, want %s %s from %s", got.Key, got.Value, got.Source, key, value, source)
	}
}

func find(t *testing.T, values []Value, key string) Value {
	t.Helper()
	for _, v := range values {
		if v.Key == key {
			return v
		}
	}
	t.Fatalf("%s is not listed", key)
	return Value{}
}

func TestListsNameTheSourceOfEveryValue(t *testing.T) {
	f := newAdminFixture(t)
	mustSet(t, f.svc, InstanceScope(), AutoCloseAfter, "1000")
	mustSet(t, f.svc, InstanceScope(), StaleTimeout, "2400000")
	mustSet(t, f.svc, BoardScope(f.board), StaleTimeout, "3600000")
	ctx := context.Background()

	board, err := f.svc.ListBoard(ctx, f.robot.AccountID, "ABC")
	if err != nil {
		t.Fatal(err)
	}
	if len(board) != len(Registry()) {
		t.Errorf("%d board settings, want all %d", len(board), len(Registry()))
	}
	wantValue(t, find(t, board, StaleTimeout), StaleTimeout, "3600000", SourceBoard)
	wantValue(t, find(t, board, AutoCloseAfter), AutoCloseAfter, "1000", SourceInstance)
	wantValue(t, find(t, board, HeartbeatInterval), HeartbeatInterval, "300000", SourceDefault)
	wantValue(t, find(t, board, ReviewModel), ReviewModel, `"human"`, SourceDefault)

	instance, err := f.svc.ListInstance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantValue(t, find(t, instance, StaleTimeout), StaleTimeout, "2400000", SourceInstance)
	wantValue(t, find(t, instance, GracePeriod), GracePeriod, "2400000", SourceDefault)
	for _, v := range instance {
		if def, _ := Lookup(v.Key); def.Levels&LevelInstance == 0 {
			t.Errorf("%s is listed for the instance but exists only per board", v.Key)
		}
	}
	_, err = f.svc.ListBoard(ctx, f.robot.AccountID, "XYZ")
	wantCode(t, err, contract.NotFound)
}

func TestSettingChangesNeedAStepUpForTheExactChange(t *testing.T) {
	f := newAdminFixture(t)
	mustSet(t, f.svc, BoardScope(f.board), DefaultPriority, `"low"`)
	mustSet(t, f.svc, BoardScope(f.board), AutoCloseAfter, "129600000")
	mustSet(t, f.svc, BoardScope(f.board), MaxActiveClaimsPerAgent, "4")
	mustSet(t, f.svc, BoardScope(f.board), AllowAgentStaleTakeover, "false")
	mustSet(t, f.svc, InstanceScope(), MaxActiveClaimsPerAgent, "2")
	for _, c := range []struct {
		call         adminCall
		params, text string
	}{
		{f.setInstance(StaleTimeout, " 3600000 "), `{"key":"stale_timeout_ms","value":3600000}`,
			"Set Stale claim timeout (stale_timeout_ms) for the whole instance to 1 hour; it is now 30 minutes (the built-in default)"},
		{f.setBoard(PolicyAgentsApproveReady, "true"), `{"board":"ABC","key":"policy_agents_approve_ready","value":true}`,
			"Set Agents may approve tickets into Ready (policy_agents_approve_ready) on board ABC to true; it is now false (the built-in default)"},
		{f.remove(DefaultPriority), `{"board":"ABC","key":"default_priority","value":null}`,
			"Remove the value of Default priority (default_priority) on board ABC: it changes from low (set on the board) to medium (the built-in default)"},
		{f.setInstance(BackupKeep, "7"), `{"key":"backup_keep","value":7}`,
			"Set Backups to keep (backup_keep) for the whole instance to 7; it is now 14 (the built-in default)"},
		{f.setInstance(AgentIdleDisable, "false"), `{"key":"agent_idle_disable","value":false}`,
			"Set Disable unused agent accounts (agent_idle_disable) for the whole instance to false; it is now true (the built-in default)"},
		{f.setInstance(BackupSchedule, `"weekly"`), `{"key":"backup_schedule","value":"weekly"}`,
			"Set Backup schedule (backup_schedule) for the whole instance to weekly; it is now daily (the built-in default)"},
		{f.setInstance(PRSyncInterval, "5400000"), `{"key":"pr_sync_interval_ms","value":5400000}`,
			"Set Synchronise pull request status every (pr_sync_interval_ms) for the whole instance to 90 minutes; it is now 0 ms = 0s (the built-in default)"},
		{f.setBoard(AutoCloseAfter, "0"), `{"board":"ABC","key":"auto_close_after_ms","value":0}`,
			"Set Close Done tickets after (auto_close_after_ms) on board ABC to 0 ms = 0s; it is now 36 hours (set on the board)"},
		{f.setBoard(MaxActiveClaimsPerAgent, "3"), `{"board":"ABC","key":"max_active_claims_per_agent","value":3}`,
			"Set Active claims per agent (max_active_claims_per_agent) on board ABC to 3; it is now 4 (set on the board)"},
		{f.setBoard(ReviewModel, `"mixed"`), `{"board":"ABC","key":"review_model","value":"mixed"}`,
			"Set Review model (review_model) on board ABC to mixed; it is now human (the built-in default)"},
		{f.remove(AutoCloseAfter), `{"board":"ABC","key":"auto_close_after_ms","value":null}`,
			"Remove the value of Close Done tickets after (auto_close_after_ms) on board ABC: it changes from 36 hours (set on the board) to 3 days (the built-in default)"},
		{f.remove(MaxActiveClaimsPerAgent), `{"board":"ABC","key":"max_active_claims_per_agent","value":null}`,
			"Remove the value of Active claims per agent (max_active_claims_per_agent) on board ABC: it changes from 4 (set on the board) to 2 (set for the instance)"},
		{f.remove(AllowAgentStaleTakeover), `{"board":"ABC","key":"allow_agent_stale_takeover","value":null}`,
			"Remove the value of Agents may take over stale claims (allow_agent_stale_takeover) on board ABC: it changes from false (set on the board) to true (the built-in default)"},
	} {
		_, err := c.call(f.actor(f.alice, ""))
		wantCode(t, err, contract.StepUpRequired)
		d, _ := errs.DetailsOf(err)
		s, err := f.stepUps.Get(context.Background(), f.alice.AccountID, d.StepUpID)
		if err != nil {
			t.Fatal(err)
		}
		if s.Action != "settings.set" || string(s.Params) != c.params || s.Description != c.text {
			t.Errorf("step-up = %s %s %q, want settings.set %s %q", s.Action, s.Params, s.Description, c.params, c.text)
		}
	}
	if n := f.count(`SELECT count(*) FROM activity`); n != 5 {
		t.Errorf("%d activity entries, want only the five from the set-up", n)
	}

	_, err := f.setBoard(PolicyAgentsApproveReady, "true")(f.actor(f.alice, ""))
	id := f.approve(err)
	for name, other := range map[string]adminCall{
		"another key":   f.setBoard(PolicyAgentsRaisePrio, "true"),
		"another value": f.setBoard(PolicyAgentsApproveReady, "false"),
		"a removal":     f.remove(DefaultPriority),
		"the instance":  f.setInstance(AgentIdleDisable, "true"),
	} {
		if _, err := other(f.actor(f.alice, id)); contract.CodeOf(err) != contract.StepUpRequired {
			t.Errorf("%s with the step-up = %v, want step_up_required", name, err)
		}
	}
	v, err := f.setBoard(PolicyAgentsApproveReady, "true")(f.actor(f.alice, id))
	if err != nil {
		t.Fatal(err)
	}
	wantValue(t, v, PolicyAgentsApproveReady, "true", SourceBoard)
	_, err = f.setBoard(PolicyAgentsApproveReady, "true")(f.actor(f.alice, id))
	wantCode(t, err, contract.StepUpRequired)
}

func TestSettingChangesAreForHumansWithAdministrativeScope(t *testing.T) {
	f := newAdminFixture(t)
	mustSet(t, f.svc, BoardScope(f.board), ReviewModel, `"mixed"`)
	limited := f.alice
	limited.Scope = auth.ScopeNoAdmin
	for name, call := range map[string]adminCall{
		"set instance": f.setInstance(BackupKeep, "3"),
		"set board":    f.setBoard(ReviewModel, `"agent"`),
		"remove":       f.remove(ReviewModel),
	} {
		for _, p := range []auth.Principal{f.robot, limited} {
			if _, err := call(f.actor(p, "")); contract.CodeOf(err) != contract.Forbidden {
				t.Errorf("%s by %s = %v, want forbidden", name, p.Name, err)
			}
		}
		if _, err := call(f.actor(auth.Principal{}, "")); contract.CodeOf(err) != contract.IdentityNotResolved {
			t.Errorf("%s without an account = %v", name, err)
		}
	}
	_, err := f.svc.SetBoard(context.Background(), f.actor(f.alice, ""), "XYZ", ReviewModel, json.RawMessage(`"agent"`))
	wantCode(t, err, contract.NotFound)
	if n := f.count(`SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("%d step-ups were recorded for refused calls", n)
	}
}

func TestRefusedSettingsAskForNoStepUp(t *testing.T) {
	f := newAdminFixture(t)
	mustSet(t, f.svc, BoardScope(f.board), StaleTimeout, "1200000")
	for _, c := range []struct {
		call          adminCall
		field, reason string
	}{
		{f.setInstance(HeartbeatInterval, "310000"), HeartbeatInterval, "on board ABC"},
		{f.setBoard(StaleTimeout, "1199999"), StaleTimeout, "must be at least 4"},
		{f.setInstance(ReviewModel, `"agent"`), ReviewModel, "per board"},
		{f.setBoard(HeartbeatInterval, "300000"), HeartbeatInterval, "whole instance"},
		{f.remove(HeartbeatInterval), HeartbeatInterval, "whole instance"},
		{f.setBoard(StaleTimeout, "null"), StaleTimeout, "must be an integer"},
		{f.setInstance("nope", "1"), "nope", "unknown setting"},
		{f.remove("nope"), "nope", "unknown setting"},
	} {
		_, err := c.call(f.actor(f.alice, ""))
		wantInvalid(t, err, c.field, c.reason)
	}
	_, err := f.remove(ReviewModel)(f.actor(f.alice, ""))
	wantCode(t, err, contract.Conflict)
	if n := f.count(`SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("%d step-ups were recorded for refused calls", n)
	}
}

func TestCombinationIsCheckedAgainWhenTheStepUpIsUsed(t *testing.T) {
	f := newAdminFixture(t)
	call := f.setInstance(HeartbeatInterval, "450000")
	_, err := call(f.actor(f.alice, ""))
	id := f.approve(err)
	mustSet(t, f.svc, BoardScope(f.board), StaleTimeout, "1200000")
	_, err = call(f.actor(f.alice, id))
	wantInvalid(t, err, HeartbeatInterval, "on board ABC")
	if n := f.count(`SELECT count(*) FROM step_up WHERE used_at IS NOT NULL`); n != 0 {
		t.Error("a refused change used its step-up")
	}
}

func TestRemovingABoardValueFallsBack(t *testing.T) {
	f := newAdminFixture(t)
	mustSet(t, f.svc, InstanceScope(), MaxActiveClaimsPerAgent, "3")
	mustSet(t, f.svc, BoardScope(f.board), MaxActiveClaimsPerAgent, "5")
	wantValue(t, f.must(f.remove(MaxActiveClaimsPerAgent)), MaxActiveClaimsPerAgent, "3", SourceInstance)
	if got := mustGet(t, f.svc, f.board, MaxActiveClaimsPerAgent); got != int64(3) {
		t.Errorf("resolved = %v, want 3", got)
	}
	rows := readActivity(t, f.st)
	last := rows[len(rows)-1]
	if last.action != ActivitySettingSet || last.field != MaxActiveClaimsPerAgent || last.oldValue.String != "5" || last.newValue.Valid {
		t.Errorf("activity = %+v, want old 5 and no new value", last)
	}
}

func TestPolicyChangesRecordWhoAndFromWhere(t *testing.T) {
	f := newAdminFixture(t)
	f.must(f.setBoard(PolicyAgentsRaisePrio, "true"))
	f.must(f.remove(PolicyAgentsRaisePrio))
	events := f.policyEvents()
	want := []string{
		`{"key":"policy_agents_raise_priority","old":false,"new":true}`,
		`{"key":"policy_agents_raise_priority","old":true,"new":false}`,
	}
	if len(events) != len(want) {
		t.Fatalf("%d policy events, want %d", len(events), len(want))
	}
	for i, e := range events {
		if string(e.Details) != want[i] {
			t.Errorf("details = %s, want %s", e.Details, want[i])
		}
		if e.AccountID != 7 || e.AccountName != "alice" || e.TokenID != 21 || e.SessionID != f.alice.SessionID || e.Interface != "api" || e.SourceIP != "192.0.2.7" || e.BoardKey != "ABC" {
			t.Errorf("event = %+v", e)
		}
	}
	n := f.count(`SELECT count(*) FROM activity WHERE action = 'setting.set' AND board_id = ? AND actor_id = 7 AND token_id = 21 AND session_id = ? AND interface = 'api'`, f.board, f.alice.SessionID)
	if n != 2 {
		t.Errorf("%d activity entries with the token and session, want 2", n)
	}
}

func TestSettingIsNotChangedWhenTheSecurityLogRefuses(t *testing.T) {
	f := newAdminFixture(t)
	_, err := f.setBoard(PolicyAgentsApproveReady, "true")(f.actor(f.alice, ""))
	id := f.approve(err)
	if _, err := f.st.Security.Writer.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON security_event BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.setBoard(PolicyAgentsApproveReady, "true")(f.actor(f.alice, id)); err == nil {
		t.Fatal("changed without a security event")
	}
	if n := f.count(`SELECT (SELECT count(*) FROM board_setting) + (SELECT count(*) FROM step_up WHERE used_at IS NOT NULL) + (SELECT count(*) FROM board_event)`); n != 0 {
		t.Error("a failed change left something behind")
	}
}

func TestBoardSettingsEmitABoardEvent(t *testing.T) {
	f := newAdminFixture(t)
	f.must(f.setInstance(BackupKeep, "3"))
	if n := f.count(`SELECT count(*) FROM board_event`); n != 0 {
		t.Errorf("an instance setting emitted %d board events", n)
	}
	f.must(f.setBoard(ReviewModel, `"mixed"`))
	var entity, change string
	if err := f.st.Task.Reader.QueryRow(`SELECT entity, change FROM board_event WHERE board_id = ?`, f.board).Scan(&entity, &change); err != nil {
		t.Fatal(err)
	}
	if entity != "board" || change != `{"setting.review_model":{"key":"review_model","value":"mixed","source":"board"}}` {
		t.Errorf("event = %s %s", entity, change)
	}
}

func TestSettingChangeIsReplayedByItsKey(t *testing.T) {
	f := newAdminFixture(t)
	value := "9007199254740993"
	call := f.setInstance(EnrollmentMaxUses, value)
	_, err := call(f.actor(f.alice, ""))
	a := f.actor(f.alice, f.approve(err))
	a.Meta.RequestKey = "once"
	a.Meta.RequestHash = write.RequestHash("PUT", "/", nil)
	for i := range 2 {
		v, err := call(a)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		wantValue(t, v, EnrollmentMaxUses, value, SourceInstance)
	}
	if n := f.count(`SELECT count(*) FROM activity`); n != 1 {
		t.Errorf("%d activity entries, want 1", n)
	}
}

func TestSettingChangesWithoutStepUpsConfiguredAreRefused(t *testing.T) {
	f := newAdminFixture(t)
	f.svc.ConfirmWith(nil)
	_, err := f.setInstance(BackupKeep, "3")(f.actor(f.alice, "anything"))
	if err == nil || !strings.Contains(fmt.Sprint(err), "not configured") {
		t.Errorf("err = %v, want not configured", err)
	}
}
