package instance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

var start = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir(), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newService(st *store.Store, now time.Time) *Service {
	s := New(st)
	s.Now = func() time.Time { return now }
	return s
}

func initService(t *testing.T, st *store.Store, now time.Time) (*Service, Started) {
	t.Helper()
	s := newService(st, now)
	started, err := s.Init(context.Background(), ProfileSolo, "Home")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	return s, started
}

func readRow(t *testing.T, st *store.Store) db.Instance {
	t.Helper()
	var row db.Instance
	err := st.ReadTx(context.Background(), func(q *store.Queries) error {
		var err error
		row, err = q.GetInstance(context.Background())
		return err
	})
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	return row
}

func tick(t *testing.T, s *Service, now time.Time) {
	t.Helper()
	if err := s.Tick(context.Background(), now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

func setMaintenance(t *testing.T, s *Service, on bool) {
	t.Helper()
	if err := s.SetMaintenance(context.Background(), on); err != nil {
		t.Fatalf("SetMaintenance(%v): %v", on, err)
	}
}

func TestInitCreatesRowAndReturnsCodeOnce(t *testing.T) {
	st := openStore(t)
	_, first := initService(t, st, start)
	if !first.Created || first.BootstrapCode == "" {
		t.Fatalf("first Init = %+v, want created with a code", first)
	}
	row := readRow(t, st)
	want := sha256.Sum256([]byte(first.BootstrapCode))
	if !bytes.Equal(row.BootstrapCodeHash, want[:]) {
		t.Fatalf("bootstrap_code_hash = %x, want %x", row.BootstrapCodeHash, want)
	}
	if bytes.Contains(row.BootstrapCodeHash, []byte(first.BootstrapCode)) {
		t.Fatal("bootstrap code stored in plain text")
	}
	uuidPattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !uuidPattern.MatchString(row.InstanceUid) {
		t.Fatalf("instance_uid = %q, want a version 4 UUID", row.InstanceUid)
	}
	if row.ID != 1 || row.Epoch != 1 || row.ClockItime != 0 || row.Profile != ProfileSolo || row.Name != "Home" {
		t.Fatalf("row = %+v", row)
	}
	if row.ClockSavedAt != start.UnixMilli() || row.CreatedAt != start.UnixMilli() {
		t.Fatalf("clock_saved_at = %d, created_at = %d, want %d", row.ClockSavedAt, row.CreatedAt, start.UnixMilli())
	}

	_, second := initService(t, st, start.Add(time.Hour))
	if second.Created || second.BootstrapCode != "" {
		t.Fatalf("second Init = %+v, want no new code", second)
	}
	again := readRow(t, st)
	if again.InstanceUid != row.InstanceUid || !bytes.Equal(again.BootstrapCodeHash, row.BootstrapCodeHash) || again.CreatedAt != row.CreatedAt {
		t.Fatalf("second Init changed the row: %+v, was %+v", again, row)
	}
}

func TestInitRejectsInvalidInput(t *testing.T) {
	st := openStore(t)
	for _, tc := range []struct {
		profile, name, field string
	}{
		{"cloud", "Home", "profile"},
		{"", "Home", "profile"},
		{ProfileTeam, "  ", "name"},
	} {
		_, err := newService(st, start).Init(context.Background(), tc.profile, tc.name)
		if !errors.Is(err, errs.ErrInvalidInput) {
			t.Fatalf("Init(%q, %q) error = %v, want invalid input", tc.profile, tc.name, err)
		}
		if details, _ := errs.DetailsOf(err); details.Field != tc.field {
			t.Fatalf("Init(%q, %q) field = %q, want %q", tc.profile, tc.name, details.Field, tc.field)
		}
	}
}

func TestTickAdvancesByElapsedWallTime(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	tick(t, s, start.Add(TickInterval))
	tick(t, s, start.Add(2*TickInterval+250*time.Millisecond))
	if got := s.NowITime(); got != 2250 {
		t.Fatalf("NowITime = %d, want 2250", got)
	}
	row := readRow(t, st)
	if row.ClockItime != 2250 || row.ClockSavedAt != start.Add(2*TickInterval+250*time.Millisecond).UnixMilli() {
		t.Fatalf("persisted clock = %d at %d", row.ClockItime, row.ClockSavedAt)
	}
}

func TestDowntimeAdvancesAtMostTwoTicks(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	tick(t, s, start.Add(TickInterval))
	before := s.NowITime()
	tick(t, s, start.Add(TickInterval+2*time.Hour))
	if got := s.NowITime() - before; got > 2*TickInterval.Milliseconds() {
		t.Fatalf("2 h downtime advanced the clock by %d ms, want at most %d", got, 2*TickInterval.Milliseconds())
	}
}

func TestDowntimeAcrossRestartAdvancesAtMostTwoTicks(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	tick(t, s, start.Add(TickInterval))
	restart := start.Add(3 * time.Hour)
	again, _ := initService(t, st, restart)
	if got := again.NowITime(); got != 1000 {
		t.Fatalf("NowITime after restart = %d, want 1000", got)
	}
	tick(t, again, restart)
	if got := again.NowITime(); got > 1000+2*TickInterval.Milliseconds() {
		t.Fatalf("NowITime after downtime = %d, want at most %d", got, 1000+2*TickInterval.Milliseconds())
	}
}

func TestWallClockGoingBackDoesNotRewindTheClock(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	tick(t, s, start.Add(TickInterval))
	tick(t, s, start.Add(-time.Hour))
	if got := s.NowITime(); got != 1000 {
		t.Fatalf("NowITime = %d, want 1000", got)
	}
	tick(t, s, start.Add(-time.Hour+TickInterval))
	if got := s.NowITime(); got != 2000 {
		t.Fatalf("NowITime = %d, want 2000", got)
	}
}

func TestStartSetsGraceDeadline(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	want := DefaultGraceDuration.Milliseconds()
	if got := s.GraceUntilITime(); got != want {
		t.Fatalf("GraceUntilITime = %d, want %d", got, want)
	}
	if !s.InGrace() {
		t.Fatal("InGrace = false right after start")
	}
	tick(t, s, start.Add(TickInterval))

	again := newService(st, start.Add(2*TickInterval))
	again.GraceDuration = func() time.Duration { return 5 * time.Minute }
	if _, err := again.Init(context.Background(), ProfileSolo, "Home"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	want = 1000 + (5 * time.Minute).Milliseconds()
	if got := again.GraceUntilITime(); got != want {
		t.Fatalf("GraceUntilITime after restart = %d, want %d", got, want)
	}
	if row := readRow(t, st); row.GraceUntilItime != want {
		t.Fatalf("persisted grace_until_itime = %d, want %d", row.GraceUntilItime, want)
	}
}

func TestGraceEndsWhenClockReachesDeadline(t *testing.T) {
	st := openStore(t)
	s := newService(st, start)
	s.GraceDuration = func() time.Duration { return 2 * TickInterval }
	if _, err := s.Init(context.Background(), ProfileTeam, "Office"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	tick(t, s, start.Add(TickInterval))
	if !s.InGrace() {
		t.Fatal("InGrace = false before the deadline")
	}
	tick(t, s, start.Add(2*TickInterval))
	if s.InGrace() {
		t.Fatal("InGrace = true at the deadline")
	}
}

func TestMaintenancePausesClockAndLeavingSetsNewGrace(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	s.GraceDuration = func() time.Duration { return 10 * time.Second }
	tick(t, s, start.Add(TickInterval))

	setMaintenance(t, s, true)
	if !s.Maintenance() || readRow(t, st).Maintenance != 1 {
		t.Fatal("maintenance flag not set")
	}
	for i := 2; i <= 5; i++ {
		tick(t, s, start.Add(time.Duration(i)*TickInterval))
	}
	if got := s.NowITime(); got != 1000 {
		t.Fatalf("NowITime in maintenance = %d, want 1000", got)
	}
	graceBefore := s.GraceUntilITime()

	setMaintenance(t, s, false)
	want := int64(1000 + 10_000)
	if got := s.GraceUntilITime(); got != want || got == graceBefore {
		t.Fatalf("GraceUntilITime after maintenance = %d, want %d", got, want)
	}
	row := readRow(t, st)
	if row.Maintenance != 0 || row.GraceUntilItime != want {
		t.Fatalf("persisted maintenance = %d, grace = %d", row.Maintenance, row.GraceUntilItime)
	}
	tick(t, s, start.Add(6*TickInterval))
	if got := s.NowITime(); got != 2000 {
		t.Fatalf("NowITime after maintenance = %d, want 2000", got)
	}
}

func TestSetMaintenanceOffWhenNotInMaintenanceKeepsGrace(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	tick(t, s, start.Add(TickInterval))
	before := s.GraceUntilITime()
	setMaintenance(t, s, false)
	if got := s.GraceUntilITime(); got != before {
		t.Fatalf("GraceUntilITime = %d, want unchanged %d", got, before)
	}
}

func TestMaintenanceSurvivesRestart(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	setMaintenance(t, s, true)
	again, _ := initService(t, st, start.Add(time.Minute))
	if !again.Maintenance() {
		t.Fatal("maintenance lost on restart")
	}
	tick(t, again, start.Add(time.Minute+TickInterval))
	if got := again.NowITime(); got != 0 {
		t.Fatalf("NowITime = %d, want 0 while in maintenance", got)
	}
}

func TestClockUseBeforeInitFails(t *testing.T) {
	s := New(openStore(t))
	if err := s.Tick(context.Background(), start); !errors.Is(err, errs.ErrInternal) {
		t.Fatalf("Tick error = %v, want internal", err)
	}
	if err := s.SetMaintenance(context.Background(), true); !errors.Is(err, errs.ErrInternal) {
		t.Fatalf("SetMaintenance error = %v, want internal", err)
	}
}

func TestBootstrapPendingUntilTheCodeIsUsed(t *testing.T) {
	st := openStore(t)
	s, _ := initService(t, st, start)
	if !s.BootstrapPendingAtInit() {
		t.Fatal("a new instance's bootstrap code is not pending")
	}
	err := st.WriteTx(context.Background(), func(q *store.Queries) error {
		_, err := q.UseBootstrapCode(context.Background(), db.UseBootstrapCodeParams{BootstrapCodeHash: readRow(t, st).BootstrapCodeHash})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	restarted, _ := initService(t, st, start.Add(time.Hour))
	if restarted.BootstrapPendingAtInit() {
		t.Fatal("a used bootstrap code is still pending after a restart")
	}
}
