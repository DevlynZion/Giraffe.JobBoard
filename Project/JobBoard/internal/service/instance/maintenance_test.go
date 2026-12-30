package instance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

var (
	zion  = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "zion", TokenID: 11, Scope: auth.ScopeFull}
	robot = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
)

type maintenanceFixture struct {
	t       *testing.T
	st      *store.Store
	clk     *Service
	stepUps *stepup.Service
	m       *Maintenance
}

func newMaintenanceFixture(t *testing.T) *maintenanceFixture {
	t.Helper()
	st := openStore(t)
	clk, _ := initService(t, st, start)
	f := &maintenanceFixture{t: t, st: st, clk: clk, stepUps: stepup.New(st)}
	f.stepUps.Now = func() time.Time { return start }
	f.m = NewMaintenance(st, write.New(st, func() time.Time { return start }), f.stepUps)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'zion', 'zion', 'human', 1), (2, 'robot', 'robot', 'agent', 1)`)
	f.exec(`INSERT INTO api_token (id, account_id, token_hash, hint, created_at) VALUES (11, 1, x'01', 'abcd', 1)`)
	f.exec(`INSERT INTO web_session (id, account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (21, 1, x'02', 1, ?, ?, ?)`,
		start.UnixMilli(), start.Add(time.Hour).UnixMilli(), start.UnixMilli())
	return f
}

func (f *maintenanceFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *maintenanceFixture) onHost(on, wantChanged bool) {
	f.t.Helper()
	changed, err := f.m.SetOnHost(context.Background(), on)
	if err != nil || changed != wantChanged {
		f.t.Fatalf("SetOnHost(%v) = %v, %v, want changed %v", on, changed, err, wantChanged)
	}
}

func (f *maintenanceFixture) confirmed(p auth.Principal, on bool) (Status, error) {
	f.t.Helper()
	a := stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, SourceIP: "127.0.0.1"}
	_, err := f.m.Set(context.Background(), a, on)
	details, _ := errs.DetailsOf(err)
	if !errors.Is(err, errs.ErrStepUpRequired) || details.StepUpID == "" {
		f.t.Fatalf("Set(%v) without a step-up = %v, want step-up required", on, err)
	}
	if err := f.stepUps.Approve(context.Background(), details.StepUpID, 21); err != nil {
		f.t.Fatal(err)
	}
	a.StepUpID = details.StepUpID
	return f.m.Set(context.Background(), a, on)
}

func (f *maintenanceFixture) maintenanceEvents() []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		all, err := sec.Events(context.Background())
		for _, e := range all {
			if e.Event == EventMaintenanceOn || e.Event == EventMaintenanceOff {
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

func TestMaintenancePausesClockAndLeavingSetsNewGrace(t *testing.T) {
	f := newMaintenanceFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('grace_period_ms', '10000', 1)`)
	tick(t, f.clk, start.Add(TickInterval))

	f.onHost(true, true)
	for i := 2; i <= 5; i++ {
		tick(t, f.clk, start.Add(time.Duration(i)*TickInterval))
	}
	if !f.clk.Maintenance() {
		t.Fatal("the clock did not notice maintenance mode")
	}
	if got := f.clk.NowITime(); got != 1000 {
		t.Fatalf("NowITime in maintenance = %d, want 1000", got)
	}
	before := f.clk.GraceUntilITime()

	f.onHost(false, true)
	want := int64(1000 + 10_000)
	if row := readRow(t, f.st); row.Maintenance != 0 || row.GraceUntilItime != want || want == before {
		t.Fatalf("persisted maintenance = %d, grace = %d, want 0 and %d", row.Maintenance, row.GraceUntilItime, want)
	}
	tick(t, f.clk, start.Add(6*TickInterval))
	if f.clk.Maintenance() || f.clk.NowITime() != 2000 || f.clk.GraceUntilITime() != want || !f.clk.InGrace() {
		t.Fatalf("after maintenance: maintenance %v, clock %d, grace %d, want off, 2000 and %d", f.clk.Maintenance(), f.clk.NowITime(), f.clk.GraceUntilITime(), want)
	}
}

func TestLeavingMaintenanceUsesTheStaleTimeoutAsDefaultGrace(t *testing.T) {
	f := newMaintenanceFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('stale_timeout_ms', '2400000', 1)`)
	f.onHost(true, true)
	f.onHost(false, true)
	if row := readRow(t, f.st); row.GraceUntilItime != 2_400_000 {
		t.Errorf("grace_until_itime = %d, want 2400000", row.GraceUntilItime)
	}
}

func TestSettingTheSameModeOnTheHostChangesNothing(t *testing.T) {
	f := newMaintenanceFixture(t)
	tick(t, f.clk, start.Add(TickInterval))
	before := readRow(t, f.st)
	f.onHost(false, false)
	if row := readRow(t, f.st); row.GraceUntilItime != before.GraceUntilItime {
		t.Errorf("grace_until_itime = %d, want unchanged %d", row.GraceUntilItime, before.GraceUntilItime)
	}
	f.onHost(true, true)
	f.onHost(true, false)
	if events := f.maintenanceEvents(); len(events) != 1 {
		t.Errorf("security events = %+v, want one", events)
	}
}

func TestMaintenanceSurvivesRestart(t *testing.T) {
	f := newMaintenanceFixture(t)
	f.onHost(true, true)
	again, _ := initService(t, f.st, start.Add(time.Minute))
	if !again.Maintenance() {
		t.Fatal("maintenance lost on restart")
	}
	tick(t, again, start.Add(time.Minute+TickInterval))
	if got := again.NowITime(); got != 0 {
		t.Fatalf("NowITime = %d, want 0 while in maintenance", got)
	}
}

func TestSetNeedsAStepUpAndRecordsWhoSwitched(t *testing.T) {
	f := newMaintenanceFixture(t)
	f.m.GitHubConfigured = func() bool { return true }
	status, err := f.confirmed(zion, true)
	if err != nil || status.InstanceUID == "" || status != (Status{InstanceUID: status.InstanceUID, Name: "Home", Profile: ProfileSolo, Maintenance: true, GitHubConfigured: true}) {
		t.Fatalf("on = %+v, %v", status, err)
	}
	web := zion
	web.TokenID, web.SessionID = 0, 21
	if status, err = f.confirmed(web, false); err != nil || status.Maintenance {
		t.Fatalf("off = %+v, %v", status, err)
	}
	f.onHost(true, true)

	events := f.maintenanceEvents()
	if len(events) != 3 {
		t.Fatalf("security events = %+v, want 3", events)
	}
	for i, want := range []store.SecurityEvent{
		{Event: EventMaintenanceOn, AccountID: 1, AccountName: "zion", TokenID: 11, Interface: "api", SourceIP: "127.0.0.1", Details: []byte(`{}`)},
		{Event: EventMaintenanceOff, AccountID: 1, AccountName: "zion", SessionID: 21, Interface: "api", SourceIP: "127.0.0.1", Details: []byte(`{}`)},
		{Event: EventMaintenanceOn, Interface: "cli", Details: []byte(`{"on_host":true}`)},
	} {
		got := events[i]
		if got.Event != want.Event || got.AccountID != want.AccountID || got.AccountName != want.AccountName || got.TokenID != want.TokenID ||
			got.SessionID != want.SessionID || got.Interface != want.Interface || got.SourceIP != want.SourceIP || string(got.Details) != string(want.Details) || !got.At.Equal(start) {
			t.Errorf("event %d = %+v, want %+v", i, got, want)
		}
	}
	var n int
	err = f.st.Task.Reader.QueryRow(`SELECT COUNT(*) FROM activity WHERE action = 'instance.maintenance' AND field = 'maintenance'`).Scan(&n)
	if err != nil || n != 3 {
		t.Errorf("history entries = %d (%v), want 3", n, err)
	}
}

func TestSetRefusals(t *testing.T) {
	f := newMaintenanceFixture(t)
	env := zion
	env.Scope = auth.ScopeNoAdmin
	for name, c := range map[string]struct {
		p    auth.Principal
		on   bool
		want contract.Code
	}{
		"agent":             {robot, true, contract.Forbidden},
		"environment token": {env, true, contract.Forbidden},
		"already off":       {zion, false, contract.Conflict},
	} {
		if _, err := f.m.Set(context.Background(), stepup.Actor{Principal: c.p}, c.on); contract.CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

func TestAStepUpToTurnOnDoesNotTurnOff(t *testing.T) {
	f := newMaintenanceFixture(t)
	a := stepup.Actor{Principal: zion, Meta: write.Meta{Interface: write.InterfaceAPI}}
	_, err := f.m.Set(context.Background(), a, true)
	details, _ := errs.DetailsOf(err)
	if err := f.stepUps.Approve(context.Background(), details.StepUpID, 21); err != nil {
		t.Fatal(err)
	}
	f.onHost(true, true)
	a.StepUpID = details.StepUpID
	if _, err := f.m.Set(context.Background(), a, false); !errors.Is(err, errs.ErrStepUpRequired) {
		t.Errorf("Set(false) with a step-up for on = %v, want step-up required", err)
	}
	if err := f.m.CheckWritable(context.Background()); !errors.Is(err, errs.ErrMaintenance) {
		t.Errorf("CheckWritable = %v, want maintenance", err)
	}
}

func TestStatusAsksEachTimeWhetherGitHubIsConfigured(t *testing.T) {
	f := newMaintenanceFixture(t)
	configured := false
	for _, answer := range []func() bool{nil, func() bool { return configured }} {
		f.m.GitHubConfigured = answer
		if status, err := f.m.Status(context.Background()); err != nil || status.GitHubConfigured {
			t.Errorf("status = %+v, %v, want no GitHub", status, err)
		}
	}
	configured = true
	if status, err := f.m.Status(context.Background()); err != nil || !status.GitHubConfigured {
		t.Errorf("status = %+v, %v, want GitHub", status, err)
	}
}

func TestMaintenanceNeedsAnInstance(t *testing.T) {
	st := openStore(t)
	m := NewMaintenance(st, write.New(st, nil), nil)
	if _, err := m.SetOnHost(context.Background(), true); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("SetOnHost = %v, want not found", err)
	}
	if _, err := m.Status(context.Background()); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("Status = %v, want not found", err)
	}
	if err := m.CheckWritable(context.Background()); err != nil {
		t.Errorf("CheckWritable = %v, want nil", err)
	}
}
