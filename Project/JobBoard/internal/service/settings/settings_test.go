package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var now = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

var alice = write.Meta{ActorID: 7, Interface: write.InterfaceWeb}

func openService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Task.Writer.ExecContext(context.Background(),
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (7, 'alice', 'alice', 'human', 1)`); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	s := New(st, write.New(st, func() time.Time { return now }))
	return s, st
}

func addBoard(t *testing.T, st *store.Store, key string) int64 {
	t.Helper()
	res, err := st.Task.Writer.ExecContext(context.Background(),
		`INSERT INTO board (key, name, created_at, updated_at) VALUES (?, ?, 1, 1)`, key, key)
	if err != nil {
		t.Fatalf("insert board %s: %v", key, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("board id: %v", err)
	}
	return id
}

func setInstanceProfile(t *testing.T, st *store.Store, profile string) {
	t.Helper()
	_, err := st.Task.Writer.ExecContext(context.Background(),
		`INSERT INTO instance (id, instance_uid, name, profile, epoch, clock_itime, clock_saved_at, grace_until_itime, maintenance, bootstrap_code_hash, created_at)
		 VALUES (1, 'uid', 'Home', ?, 1, 0, 1, 0, 0, zeroblob(32), 1)`, profile)
	if err != nil {
		t.Fatalf("insert instance: %v", err)
	}
}

func mustSet(t *testing.T, s *Service, scope Scope, key, value string) {
	t.Helper()
	if err := s.Set(context.Background(), scope, key, json.RawMessage(value), alice); err != nil {
		t.Fatalf("Set(%+v, %s, %s): %v", scope, key, value, err)
	}
}

func mustGet(t *testing.T, s *Service, boardID int64, key string) any {
	t.Helper()
	value, err := s.Get(context.Background(), boardID, key)
	if err != nil {
		t.Fatalf("Get(%d, %s): %v", boardID, key, err)
	}
	return value
}

func wantInvalid(t *testing.T, err error, field, reasonPart string) {
	t.Helper()
	if !errors.Is(err, errs.ErrInvalidInput) {
		t.Fatalf("err = %v, want invalid_input", err)
	}
	details, _ := errs.DetailsOf(err)
	if details.Field != field {
		t.Errorf("field = %q, want %q", details.Field, field)
	}
	if !strings.Contains(details.Reason, reasonPart) {
		t.Errorf("reason = %q, want it to contain %q", details.Reason, reasonPart)
	}
}

func TestRegistryHasEveryDesignSetting(t *testing.T) {
	want := map[string]any{
		AutoCloseAfter:           int64(3 * 24 * time.Hour / time.Millisecond),
		HeartbeatInterval:        int64(5 * time.Minute / time.Millisecond),
		StaleTimeout:             int64(30 * time.Minute / time.Millisecond),
		GracePeriod:              int64(30 * time.Minute / time.Millisecond),
		AllowAgentStaleTakeover:  true,
		MaxActiveClaimsPerAgent:  int64(1),
		ReviewModel:              "human",
		PolicyAgentsApproveReady: false,
		PolicyAgentsRaisePrio:    false,
		DefaultPriority:          "medium",
		AgentIdleDisable:         true,
		AgentIdleAfter:           int64(14 * 24 * time.Hour / time.Millisecond),
		EnrollmentLifetime:       int64(30 * 24 * time.Hour / time.Millisecond),
		EnrollmentMaxUses:        int64(50),
		NextPreviewSize:          int64(5),
		ClaimNextMaxWait:         int64(90 * time.Second / time.Millisecond),
		ListDefaultLimit:         int64(50),
		RateLimitPerAccount:      int64(3000),
		RateLimitGlobal:          int64(30000),
		ClearoutGrace:            int64(7 * 24 * time.Hour / time.Millisecond),
		SecurityLogRetention:     int64(365 * 24 * time.Hour / time.Millisecond),
		BackupSchedule:           "daily",
		BackupKeep:               int64(14),
		PRSyncInterval:           int64(0),
		GitHubBudgetReservePct:   int64(20),
		GitHubGatewayMode:        "off",
	}
	if got := len(Registry()); got != len(want) {
		t.Errorf("registry has %d keys, want %d", got, len(want))
	}
	s, _ := openService(t)
	for key, value := range want {
		if got := mustGet(t, s, 0, key); got != value {
			t.Errorf("default %s = %#v, want %#v", key, got, value)
		}
	}
}

func TestRegistryDefaultsPassTheirOwnValidation(t *testing.T) {
	for _, def := range Registry() {
		if def.DefaultFrom != "" {
			continue
		}
		for _, value := range []any{def.Default, def.TeamDefault} {
			if value == nil {
				continue
			}
			raw, _ := json.Marshal(value)
			if _, err := decode(def, raw); err != nil {
				t.Errorf("default %s = %s fails validation: %v", def.Key, raw, err)
			}
		}
	}
}

func TestLevels(t *testing.T) {
	cases := map[string]Level{
		AutoCloseAfter:           LevelInstance | LevelBoard,
		HeartbeatInterval:        LevelInstance,
		StaleTimeout:             LevelInstance | LevelBoard,
		GracePeriod:              LevelInstance,
		AllowAgentStaleTakeover:  LevelInstance | LevelBoard,
		MaxActiveClaimsPerAgent:  LevelInstance | LevelBoard,
		ReviewModel:              LevelBoard,
		PolicyAgentsApproveReady: LevelBoard,
		PolicyAgentsRaisePrio:    LevelBoard,
		DefaultPriority:          LevelBoard,
		PRSyncInterval:           LevelInstance | LevelBoard,
		GitHubGatewayMode:        LevelInstance,
	}
	for key, want := range cases {
		def, ok := Lookup(key)
		if !ok {
			t.Fatalf("Lookup(%s) missing", key)
		}
		if def.Levels != want {
			t.Errorf("%s levels = %b, want %b", key, def.Levels, want)
		}
	}
}

func TestTeamProfileDefaults(t *testing.T) {
	s, st := openService(t)
	setInstanceProfile(t, st, "team")
	if got := mustGet(t, s, 0, RateLimitPerAccount); got != int64(600) {
		t.Errorf("team rate_limit_per_account = %v, want 600", got)
	}
	if got := mustGet(t, s, 0, RateLimitGlobal); got != int64(120000) {
		t.Errorf("team rate_limit_global = %v, want 120000", got)
	}
}

func TestSoloProfileDefaults(t *testing.T) {
	s, st := openService(t)
	setInstanceProfile(t, st, "solo")
	if got := mustGet(t, s, 0, RateLimitPerAccount); got != int64(3000) {
		t.Errorf("solo rate_limit_per_account = %v, want 3000", got)
	}
}

func TestInstanceOverride(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	mustSet(t, s, InstanceScope(), MaxActiveClaimsPerAgent, "3")
	if got := mustGet(t, s, 0, MaxActiveClaimsPerAgent); got != int64(3) {
		t.Errorf("instance value = %v, want 3", got)
	}
	if got := mustGet(t, s, board, MaxActiveClaimsPerAgent); got != int64(3) {
		t.Errorf("board without override = %v, want instance value 3", got)
	}
}

func TestBoardOverrideWins(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	other := addBoard(t, st, "XYZ")
	mustSet(t, s, InstanceScope(), AutoCloseAfter, "3600000")
	mustSet(t, s, BoardScope(board), AutoCloseAfter, "0")
	if got := mustGet(t, s, board, AutoCloseAfter); got != int64(0) {
		t.Errorf("board override = %v, want 0", got)
	}
	if got := mustGet(t, s, other, AutoCloseAfter); got != int64(3600000) {
		t.Errorf("other board = %v, want instance 3600000", got)
	}
	if got := mustGet(t, s, 0, AutoCloseAfter); got != int64(3600000) {
		t.Errorf("instance = %v, want 3600000", got)
	}
	mustSet(t, s, BoardScope(board), AutoCloseAfter, "7200000")
	if got := mustGet(t, s, board, AutoCloseAfter); got != int64(7200000) {
		t.Errorf("updated board override = %v, want 7200000", got)
	}
}

func TestBoardOnlySettingUsesDefaultThenOverride(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	if got := mustGet(t, s, board, ReviewModel); got != "human" {
		t.Errorf("review_model default = %v, want human", got)
	}
	mustSet(t, s, BoardScope(board), ReviewModel, `"mixed"`)
	if got := mustGet(t, s, board, ReviewModel); got != "mixed" {
		t.Errorf("review_model = %v, want mixed", got)
	}
}

func TestGracePeriodDefaultsToInstanceStaleTimeout(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	mustSet(t, s, InstanceScope(), StaleTimeout, "3600000")
	mustSet(t, s, BoardScope(board), StaleTimeout, "7200000")
	if got := mustGet(t, s, board, GracePeriod); got != int64(3600000) {
		t.Errorf("grace = %v, want instance stale timeout 3600000", got)
	}
	mustSet(t, s, InstanceScope(), GracePeriod, "60000")
	if got := mustGet(t, s, 0, GracePeriod); got != int64(60000) {
		t.Errorf("grace = %v, want 60000", got)
	}
}

func TestTypedGetters(t *testing.T) {
	s, _ := openService(t)
	ctx := context.Background()
	d, err := s.Duration(ctx, 0, HeartbeatInterval)
	if err != nil || d != 5*time.Minute {
		t.Errorf("Duration = %v, %v; want 5m", d, err)
	}
	b, err := s.Bool(ctx, 0, AgentIdleDisable)
	if err != nil || !b {
		t.Errorf("Bool = %v, %v; want true", b, err)
	}
	str, err := s.String(ctx, 0, GitHubGatewayMode)
	if err != nil || str != "off" {
		t.Errorf("String = %q, %v; want off", str, err)
	}
	n, err := s.Int(ctx, 0, BackupKeep)
	if err != nil || n != 14 {
		t.Errorf("Int = %v, %v; want 14", n, err)
	}
	if _, err := s.Bool(ctx, 0, BackupKeep); err == nil {
		t.Error("Bool on an integer setting succeeded")
	}
	if _, err := s.Duration(ctx, 0, BackupKeep); err == nil {
		t.Error("Duration on an integer setting succeeded")
	}
}

func TestStoredAsCanonicalJSONWithActor(t *testing.T) {
	s, st := openService(t)
	mustSet(t, s, InstanceScope(), AgentIdleDisable, " false ")
	var value string
	var updatedAt int64
	var updatedBy sql.NullInt64
	err := st.Task.Reader.QueryRowContext(context.Background(),
		`SELECT value, updated_at, updated_by FROM instance_setting WHERE key = ?`, AgentIdleDisable).Scan(&value, &updatedAt, &updatedBy)
	if err != nil {
		t.Fatalf("read row: %v", err)
	}
	if value != "false" || updatedAt != now.UnixMilli() || updatedBy.Int64 != 7 {
		t.Errorf("row = %q, %d, %v; want false, %d, 7", value, updatedAt, updatedBy, now.UnixMilli())
	}
}

func TestStaleBelowFourHeartbeatsRejectedAtInstance(t *testing.T) {
	s, _ := openService(t)
	err := s.Set(context.Background(), InstanceScope(), StaleTimeout, json.RawMessage("1199999"), alice)
	wantInvalid(t, err, StaleTimeout, "at instance level")
	mustSet(t, s, InstanceScope(), StaleTimeout, "1200000")
	err = s.Set(context.Background(), InstanceScope(), HeartbeatInterval, json.RawMessage("300001"), alice)
	wantInvalid(t, err, HeartbeatInterval, "at instance level")
	if got := mustGet(t, s, 0, HeartbeatInterval); got != int64(300000) {
		t.Errorf("rejected heartbeat was saved: %v", got)
	}
}

func TestStaleBelowFourHeartbeatsRejectedOnBoard(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	err := s.Set(context.Background(), BoardScope(board), StaleTimeout, json.RawMessage("600000"), alice)
	wantInvalid(t, err, StaleTimeout, "on board ABC")
	if got := mustGet(t, s, board, StaleTimeout); got != int64(1800000) {
		t.Errorf("rejected board stale timeout was saved: %v", got)
	}
}

func TestInstanceHeartbeatChangeBreakingBoardOverrideRejected(t *testing.T) {
	s, st := openService(t)
	addBoard(t, st, "ABC")
	tight := addBoard(t, st, "TIGHT")
	mustSet(t, s, BoardScope(tight), StaleTimeout, "1200000")
	mustSet(t, s, InstanceScope(), HeartbeatInterval, "300000")
	err := s.Set(context.Background(), InstanceScope(), HeartbeatInterval, json.RawMessage("400000"), alice)
	wantInvalid(t, err, HeartbeatInterval, "on board TIGHT")
	if got := mustGet(t, s, 0, HeartbeatInterval); got != int64(300000) {
		t.Errorf("rejected heartbeat was saved: %v", got)
	}
	mustSet(t, s, InstanceScope(), HeartbeatInterval, "60000")
}

func TestInstanceStaleChangeIgnoresBoardsThatOverrideIt(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	mustSet(t, s, BoardScope(board), StaleTimeout, "3600000")
	mustSet(t, s, InstanceScope(), StaleTimeout, "3600000")
	mustSet(t, s, InstanceScope(), HeartbeatInterval, "600000")
	err := s.Set(context.Background(), InstanceScope(), StaleTimeout, json.RawMessage("2000000"), alice)
	wantInvalid(t, err, StaleTimeout, "at instance level")
}

func TestDeletedBoardOverridesAreNotChecked(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "OLD")
	mustSet(t, s, BoardScope(board), StaleTimeout, "1200000")
	if _, err := st.Task.Writer.ExecContext(context.Background(), `UPDATE board SET deleted_at = 1 WHERE id = ?`, board); err != nil {
		t.Fatalf("delete board: %v", err)
	}
	mustSet(t, s, InstanceScope(), StaleTimeout, "3600000")
	mustSet(t, s, InstanceScope(), HeartbeatInterval, "600000")
	err := s.Set(context.Background(), BoardScope(board), StaleTimeout, json.RawMessage("3600000"), alice)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("set on deleted board: err = %v, want not_found", err)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	s, _ := openService(t)
	err := s.Set(context.Background(), InstanceScope(), "no_such_setting", json.RawMessage("1"), alice)
	wantInvalid(t, err, "no_such_setting", "unknown setting")
	_, err = s.Get(context.Background(), 0, "no_such_setting")
	wantInvalid(t, err, "no_such_setting", "unknown setting")
}

func TestWrongTypeRejected(t *testing.T) {
	cases := []struct {
		key, value, reason string
	}{
		{HeartbeatInterval, `"5m"`, "integer number of milliseconds"},
		{HeartbeatInterval, `300000.5`, "integer number of milliseconds"},
		{HeartbeatInterval, `true`, "integer number of milliseconds"},
		{MaxActiveClaimsPerAgent, `"1"`, "integer"},
		{AgentIdleDisable, `1`, "true or false"},
		{AgentIdleDisable, `"true"`, "true or false"},
		{GitHubGatewayMode, `"push"`, "one of"},
		{GitHubGatewayMode, `1`, "one of"},
		{BackupKeep, `not json`, "not valid JSON"},
		{BackupKeep, `1 2`, "single JSON value"},
		{BackupKeep, ``, "not valid JSON"},
	}
	s, _ := openService(t)
	for _, c := range cases {
		err := s.Set(context.Background(), InstanceScope(), c.key, json.RawMessage(c.value), alice)
		wantInvalid(t, err, c.key, c.reason)
	}
}

func TestRangeRejected(t *testing.T) {
	cases := []struct {
		key, value, reason string
	}{
		{MaxActiveClaimsPerAgent, `0`, "at least 1"},
		{GitHubBudgetReservePct, `101`, "at most 100"},
		{AutoCloseAfter, `-1`, "at least 0"},
		{PRSyncInterval, `60000`, "0 (off) or at least 900000"},
	}
	s, _ := openService(t)
	for _, c := range cases {
		err := s.Set(context.Background(), InstanceScope(), c.key, json.RawMessage(c.value), alice)
		wantInvalid(t, err, c.key, c.reason)
	}
	mustSet(t, s, InstanceScope(), PRSyncInterval, "0")
	mustSet(t, s, InstanceScope(), PRSyncInterval, "900000")
	mustSet(t, s, InstanceScope(), GitHubBudgetReservePct, "100")
}

func TestLevelRejected(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	err := s.Set(context.Background(), BoardScope(board), HeartbeatInterval, json.RawMessage("60000"), alice)
	wantInvalid(t, err, HeartbeatInterval, "whole instance")
	err = s.Set(context.Background(), InstanceScope(), ReviewModel, json.RawMessage(`"agent"`), alice)
	wantInvalid(t, err, ReviewModel, "per board")
}

func TestUnknownBoardRejected(t *testing.T) {
	s, _ := openService(t)
	err := s.Set(context.Background(), BoardScope(99), AutoCloseAfter, json.RawMessage("0"), alice)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("err = %v, want not_found", err)
	}
}

func TestSystemActorStoredAsNull(t *testing.T) {
	s, st := openService(t)
	if err := s.Set(context.Background(), InstanceScope(), BackupKeep, json.RawMessage("3"), write.Meta{}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	var updatedBy sql.NullInt64
	if err := st.Task.Reader.QueryRowContext(context.Background(),
		`SELECT updated_by FROM instance_setting WHERE key = ?`, BackupKeep).Scan(&updatedBy); err != nil {
		t.Fatalf("read: %v", err)
	}
	if updatedBy.Valid {
		t.Errorf("updated_by = %v, want NULL", updatedBy)
	}
}

func TestEveryDurationHasASafeMaximum(t *testing.T) {
	limit := int64(math.MaxInt64 / int64(time.Millisecond))
	for _, def := range Registry() {
		if def.Kind != KindDuration {
			continue
		}
		if def.Max <= 0 || def.Max > MaxDuration || def.Max > limit {
			t.Errorf("%s max = %d, want 1..%d", def.Key, def.Max, MaxDuration)
		}
	}
	if MaxDuration != int64(100*365*24*time.Hour/time.Millisecond) {
		t.Errorf("MaxDuration = %d, want 100 years of 365 days", MaxDuration)
	}
}

func TestDurationAboveMaximumRejected(t *testing.T) {
	s, _ := openService(t)
	over := strconv.FormatInt(MaxDuration+1, 10)
	for _, def := range Registry() {
		if def.Kind != KindDuration {
			continue
		}
		err := s.Set(context.Background(), InstanceScope(), def.Key, json.RawMessage(over), alice)
		wantInvalid(t, err, def.Key, "at most "+strconv.FormatInt(MaxDuration, 10))
	}
	mustSet(t, s, InstanceScope(), AutoCloseAfter, strconv.FormatInt(MaxDuration, 10))
	d, err := s.Duration(context.Background(), 0, AutoCloseAfter)
	if err != nil || d != time.Duration(MaxDuration)*time.Millisecond || d <= 0 {
		t.Errorf("Duration = %v, %v; want 100 years", d, err)
	}
}

func TestHugeHeartbeatRejected(t *testing.T) {
	s, _ := openService(t)
	err := s.Set(context.Background(), InstanceScope(), HeartbeatInterval, json.RawMessage("4611686018427387904"), alice)
	wantInvalid(t, err, HeartbeatInterval, "at most")
	if got := mustGet(t, s, 0, HeartbeatInterval); got != int64(5*time.Minute/time.Millisecond) {
		t.Errorf("heartbeat = %v, want the default", got)
	}
}

func TestStaleRuleDoesNotOverflow(t *testing.T) {
	values := func(stale, heartbeat int64) func(string) any {
		return func(key string) any {
			if key == StaleTimeout {
				return stale
			}
			return heartbeat
		}
	}
	cases := []struct {
		stale, heartbeat int64
		ok               bool
	}{
		{1800000, 1 << 62, false},
		{1800000, math.MaxInt64, false},
		{math.MaxInt64, math.MaxInt64 / 4, true},
		{1200000, 300000, true},
		{1199999, 300000, false},
		{1200003, 300000, true},
		{MaxDuration, MaxDuration, false},
	}
	for _, c := range cases {
		problem := staleAtLeastFourHeartbeats(values(c.stale, c.heartbeat))
		if (problem == "") != c.ok {
			t.Errorf("stale %d, heartbeat %d: problem %q, want ok = %v", c.stale, c.heartbeat, problem, c.ok)
		}
	}
}

func TestGetUnknownBoardIsNotFound(t *testing.T) {
	s, st := openService(t)
	if _, err := s.Get(context.Background(), 99, AutoCloseAfter); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("unknown board: err = %v, want not_found", err)
	}
	board := addBoard(t, st, "GONE")
	if _, err := st.Task.Writer.ExecContext(context.Background(), `UPDATE board SET deleted_at = 1 WHERE id = ?`, board); err != nil {
		t.Fatalf("delete board: %v", err)
	}
	if _, err := s.Get(context.Background(), board, AutoCloseAfter); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("deleted board: err = %v, want not_found", err)
	}
}

func TestMalformedStoredValueNamesItsScope(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "BAD")
	if _, err := st.Task.Writer.ExecContext(context.Background(),
		`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, ?, '"x"', 1)`, board, AutoCloseAfter); err != nil {
		t.Fatalf("insert: %v", err)
	}
	_, err := s.Get(context.Background(), 0, AutoCloseAfter)
	if err == nil || !strings.Contains(err.Error(), "board BAD") || !strings.Contains(err.Error(), AutoCloseAfter) {
		t.Errorf("board value: err = %v, want it to name board BAD and the key", err)
	}
	if _, err := st.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_setting`); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.Task.Writer.ExecContext(context.Background(),
		`INSERT INTO instance_setting (key, value, updated_at) VALUES (?, 'true', 1)`, BackupKeep); err != nil {
		t.Fatalf("insert: %v", err)
	}
	_, err = s.Get(context.Background(), 0, BackupKeep)
	if err == nil || !strings.Contains(err.Error(), "instance") || !strings.Contains(err.Error(), BackupKeep) {
		t.Errorf("instance value: err = %v, want it to name the instance and the key", err)
	}
}

type activityRow struct {
	boardID  sql.NullInt64
	actorID  sql.NullInt64
	iface    string
	action   string
	field    string
	oldValue sql.NullString
	newValue sql.NullString
	at       int64
}

func readActivity(t *testing.T, st *store.Store) []activityRow {
	t.Helper()
	rows, err := st.Task.Reader.QueryContext(context.Background(),
		`SELECT board_id, actor_id, interface, action, field, old_value, new_value, at FROM activity ORDER BY id`)
	if err != nil {
		t.Fatalf("read activity: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []activityRow
	for rows.Next() {
		var r activityRow
		if err := rows.Scan(&r.boardID, &r.actorID, &r.iface, &r.action, &r.field, &r.oldValue, &r.newValue, &r.at); err != nil {
			t.Fatalf("scan activity: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("activity rows: %v", err)
	}
	return out
}

func TestSetRecordsActivity(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	mustSet(t, s, InstanceScope(), BackupKeep, "3")
	mustSet(t, s, BoardScope(board), ReviewModel, `"agent"`)
	mustSet(t, s, BoardScope(board), ReviewModel, `"mixed"`)
	if err := s.Set(context.Background(), InstanceScope(), AgentIdleDisable, json.RawMessage("false"), write.Meta{}); err != nil {
		t.Fatalf("system Set: %v", err)
	}
	got := readActivity(t, st)
	if len(got) != 4 {
		t.Fatalf("activity rows = %d, want 4", len(got))
	}
	want := []struct {
		board          int64
		actor          int64
		iface          string
		field          string
		oldValue, newV string
	}{
		{0, 7, "web", BackupKeep, "", "3"},
		{board, 7, "web", ReviewModel, "", `"agent"`},
		{board, 7, "web", ReviewModel, `"agent"`, `"mixed"`},
		{0, 0, "system", AgentIdleDisable, "", "false"},
	}
	for i, w := range want {
		r := got[i]
		if r.boardID.Int64 != w.board || r.boardID.Valid != (w.board != 0) {
			t.Errorf("row %d board = %v, want %d", i, r.boardID, w.board)
		}
		if r.actorID.Int64 != w.actor || r.actorID.Valid != (w.actor != 0) {
			t.Errorf("row %d actor = %v, want %d", i, r.actorID, w.actor)
		}
		if r.iface != w.iface || r.action != ActivitySettingSet || r.field != w.field || r.at != now.UnixMilli() {
			t.Errorf("row %d = %s %s %s at %d, want %s %s %s at %d", i, r.iface, r.action, r.field, r.at, w.iface, ActivitySettingSet, w.field, now.UnixMilli())
		}
		if r.oldValue.String != w.oldValue || r.oldValue.Valid != (w.oldValue != "") {
			t.Errorf("row %d old = %v, want %q", i, r.oldValue, w.oldValue)
		}
		if r.newValue.String != w.newV {
			t.Errorf("row %d new = %v, want %q", i, r.newValue, w.newV)
		}
	}
}

func TestRejectedSetRecordsNoActivity(t *testing.T) {
	s, st := openService(t)
	err := s.Set(context.Background(), InstanceScope(), StaleTimeout, json.RawMessage("1199999"), alice)
	wantInvalid(t, err, StaleTimeout, "at instance level")
	if got := readActivity(t, st); len(got) != 0 {
		t.Errorf("activity rows = %d, want 0", len(got))
	}
}
