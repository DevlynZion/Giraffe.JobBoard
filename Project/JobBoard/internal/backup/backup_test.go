package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

var (
	alice = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull, TokenID: 7}
	robot = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
)

type fixture struct {
	t       *testing.T
	st      *store.Store
	dataDir string
	root    string
	now     time.Time
	stepUps *stepup.Service
	svc     *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dataDir: t.TempDir(), now: time.Date(2026, 12, 23, 14, 30, 5, 123e6, time.UTC)}
	f.root = filepath.Join(f.dataDir, "backups")
	st, err := store.Open(context.Background(), f.dataDir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f.st = st
	clock := func() time.Time { return f.now }
	f.stepUps = stepup.New(st)
	f.stepUps.Now = clock
	f.svc = New(st, write.New(st, clock), f.stepUps, f.dataDir, f.root)
	f.svc.Now = clock
	f.svc.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, epoch, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 3, 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1)`)
	f.exec(`INSERT INTO api_token (id, account_id, token_hash, label, hint, created_at) VALUES (7, 1, randomblob(32), 'cli', 'abcd', 1)`)
	f.exec(`INSERT INTO board (id, key, name, default_branch, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 'main', 1, 1)`)
	f.exec(`INSERT INTO ticket (board_id, number, title, rank, created_at, updated_at) VALUES (1, 1, 'Giraffe feeding', 'a', 1, 1)`)
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) take(kind Kind) Backup {
	f.t.Helper()
	b, err := f.svc.Take(context.Background(), kind)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *fixture) run() {
	f.t.Helper()
	if more, err := f.svc.Run(context.Background(), 0); err != nil || more {
		f.t.Fatalf("Run = %v, %v", more, err)
	}
}

func (f *fixture) backups() []Backup {
	f.t.Helper()
	list, err := f.svc.List(context.Background(), alice)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *fixture) folders() []string {
	f.t.Helper()
	entries, err := os.ReadDir(f.root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (f *fixture) breakRoot() func() {
	f.t.Helper()
	if err := os.RemoveAll(f.root); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.root, []byte("not a folder"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return func() {
		if err := os.Remove(f.root); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) actor(p auth.Principal, stepUpID, key string) stepup.Actor {
	return stepup.Actor{
		Principal: p,
		Meta:      write.Meta{Interface: write.InterfaceAPI, RequestKey: key, RequestHash: write.RequestHash("POST", "/backups", nil)},
		StepUpID:  stepUpID,
		SourceIP:  "192.0.2.7",
	}
}

func (f *fixture) approved() string {
	f.t.Helper()
	_, err := f.svc.Create(context.Background(), f.actor(alice, "", "k"))
	d, _ := errs.DetailsOf(err)
	if !errors.Is(err, errs.ErrStepUpRequired) || d.StepUpID == "" {
		f.t.Fatalf("Create without a step-up = %v", err)
	}
	now := f.now.UnixMilli()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 3, ?1, ?1 + 3600000, ?1)`, now)
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, session); err != nil {
		f.t.Fatal(err)
	}
	return d.StepUpID
}

func (f *fixture) created() []store.SecurityEvent {
	f.t.Helper()
	var out []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		for _, e := range events {
			if e.Event == EventCreate {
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

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func restored(t *testing.T, path string) *store.Store {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(path)); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), dir, store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatalf("open the backup: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func restoredAny(t *testing.T, path string) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(path)); err != nil {
		t.Fatal(err)
	}
	every := fstest.MapFS{"9999_all.sql": {}}
	st, err := store.Open(context.Background(), dir, store.Options{TaskMigrations: every})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st.Task.Reader
}

func TestBackupOpensWithTheSameRowsAndItsChecksum(t *testing.T) {
	f := newFixture(t)
	err := f.st.SecurityWrite(context.Background(), func(sec *store.Security) error {
		return sec.AppendEvent(context.Background(), store.SecurityEvent{At: f.now, Event: "signin.ok", AccountName: "alice"})
	})
	if err != nil {
		t.Fatal(err)
	}
	b := f.take(KindScheduled)
	if b.Path != filepath.Join(f.root, "20261223T143005.123Z-scheduled") || b.SchemaVersion < 1 || b.Epoch != 3 || !b.Succeeded() || !b.StartedAt.Equal(f.now) {
		t.Errorf("backup = %+v", b)
	}

	var size int64
	var sums strings.Builder
	for _, name := range []string{store.TaskFileName, store.SecurityFileName} {
		body := readFile(t, filepath.Join(b.Path, name))
		size += int64(len(body))
		sum := sha256.Sum256(body)
		sums.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	if got := string(readFile(t, filepath.Join(b.Path, SumsFileName))); got != sums.String() {
		t.Errorf("%s = %q, want %q", SumsFileName, got, sums.String())
	}
	if want := sha256.Sum256([]byte(sums.String())); !bytes.Equal(b.SHA256, want[:]) || b.SizeBytes != size {
		t.Errorf("sha256 = %x, size %d, want %x, %d", b.SHA256, b.SizeBytes, want, size)
	}

	st := restored(t, b.Path)
	for _, d := range []*store.Database{st.Task, st.Security} {
		var ok string
		if err := d.Reader.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
			t.Errorf("%s integrity_check = %q, %v", d.Name, ok, err)
		}
	}
	for query, pools := range map[string][2]*store.Database{
		`SELECT group_concat(id || name || kind) FROM account`:                    {f.st.Task, st.Task},
		`SELECT group_concat(board_id || number || title) FROM ticket`:            {f.st.Task, st.Task},
		`SELECT count(*) FROM ticket_fts WHERE ticket_fts MATCH 'giraffe'`:        {f.st.Task, st.Task},
		`SELECT group_concat(version || '/' || applied_at) FROM schema_migration`: {f.st.Task, st.Task},
		`SELECT group_concat(event || at || account_name) FROM security_event`:    {f.st.Security, st.Security},
	} {
		var live, copied string
		if err := pools[0].Reader.QueryRow(query).Scan(&live); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		if err := pools[1].Reader.QueryRow(query).Scan(&copied); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		if live != copied || live == "" || live == "0" {
			t.Errorf("%s: backup has %q, live has %q", query, copied, live)
		}
	}
}

func TestBackupIsOwnerOnly(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindManual)
	for _, dir := range []string{f.root, b.Path} {
		if changed, err := fsperm.OwnerOnlyDir(dir); err != nil || changed {
			t.Errorf("%s was not owner-only (%v)", dir, err)
		}
	}
	for _, name := range []string{store.TaskFileName, store.SecurityFileName, SumsFileName} {
		if changed, err := fsperm.OwnerOnlyFile(filepath.Join(b.Path, name)); err != nil || changed {
			t.Errorf("%s was not owner-only (%v)", name, err)
		}
	}
}

func TestRetentionKeepsTheNewestOfEachKind(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '2', 1)`)
	manual := f.take(KindManual)
	var scheduled []Backup
	for range 4 {
		f.now = f.now.Add(time.Hour)
		scheduled = append(scheduled, f.take(KindScheduled))
	}
	want := []string{filepath.Base(manual.Path), filepath.Base(scheduled[2].Path), filepath.Base(scheduled[3].Path)}
	if got := f.folders(); !slices.Equal(got, want) {
		t.Errorf("folders = %v, want %v", got, want)
	}
	if got := f.backups(); len(got) != 3 || got[0].ID != scheduled[3].ID || got[1].ID != scheduled[2].ID || got[2].ID != manual.ID {
		t.Errorf("rows = %+v", got)
	}
}

func TestRetentionDefaultsToFourteenAndCountsFailuresApart(t *testing.T) {
	var newestFirst []Backup
	for id := int64(40); id > 0; id-- {
		b := Backup{ID: id, Kind: KindScheduled, FinishedAt: time.UnixMilli(id)}
		if id%2 == 0 {
			b.Error = "disk full"
		}
		newestFirst = append(newestFirst, b)
	}
	newestFirst = append(newestFirst, Backup{ID: 100, Kind: KindScheduled}, Backup{ID: 101, Kind: KindManual, FinishedAt: time.UnixMilli(1)})
	out := expired(newestFirst, KindScheduled, 14, time.UnixMilli(1000), "")
	var ids []int64
	for _, b := range out {
		ids = append(ids, b.ID)
	}
	if want := []int64{12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}; !slices.Equal(ids, want) {
		t.Errorf("expired = %v, want %v", ids, want)
	}
	f := newFixture(t)
	for range 15 {
		f.now = f.now.Add(time.Second)
		f.take(KindScheduled)
	}
	if n := len(f.folders()); n != 14 {
		t.Errorf("kept %d backups by default, want 14", n)
	}
}

func TestRetentionSurvivesAClockThatWasAhead(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '1', 1)`)
	right := f.now
	f.now = right.Add(365 * 24 * time.Hour)
	f.take(KindManual)
	f.now = right
	b := f.take(KindManual)
	if got := f.backups(); len(got) != 1 || got[0].ID != b.ID || !slices.Equal(f.folders(), []string{filepath.Base(b.Path)}) {
		t.Errorf("backups = %+v, want only the one just taken", got)
	}
}

func TestRetentionKeepsTheBackupJustTakenWhenTheClockStepsBack(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '2', 1)`)
	f.take(KindPreClearout)
	f.now = f.now.Add(time.Hour)
	second := f.take(KindPreClearout)
	f.now = f.now.Add(time.Hour)
	corrected, ahead := f.now, f.now.Add(8*time.Hour)
	calls := 0
	f.svc.Now = func() time.Time {
		if calls++; calls == 1 {
			return ahead
		}
		return corrected
	}
	b := f.take(KindPreClearout)
	if !b.StartedAt.Equal(ahead) || !b.FinishedAt.Equal(corrected) {
		t.Fatalf("backup = %+v, want the clock to step back while it is taken", b)
	}
	if got := f.backups(); len(got) != 2 || got[0].ID != b.ID || got[1].ID != second.ID {
		t.Errorf("backups = %+v, want %d and %d", got, b.ID, second.ID)
	}
	if _, err := verify(b.Path); err != nil {
		t.Errorf("the backup just taken is gone: %v", err)
	}
}

func TestRetentionNeverDeletesOutsideItsOwnFolder(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(t.TempDir(), "20260101T030000.000Z-scheduled")
	unknown := filepath.Join(f.root, "keep-me")
	for _, dir := range []string{other, unknown} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		f.exec(`INSERT INTO backup (kind, path, started_at, finished_at, schema_version, epoch) VALUES ('scheduled', ?, 1, 1, 1, 1)`, dir)
	}
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '1', 1)`)
	f.take(KindScheduled)
	if n := len(f.backups()); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
	for _, dir := range []string{other, unknown} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s was deleted: %v", dir, err)
		}
	}
}

func TestScheduledJob(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE instance SET maintenance = 1`)
	f.run()
	if n := len(f.backups()); n != 0 {
		t.Fatalf("%d backups in maintenance mode", n)
	}
	f.exec(`UPDATE instance SET maintenance = 0`)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_schedule', '"off"', 1)`)
	f.run()
	if n := len(f.backups()); n != 0 {
		t.Fatalf("%d backups while the schedule is off", n)
	}
	f.exec(`DELETE FROM instance_setting`)
	f.run()
	f.now = f.now.Add(time.Minute)
	f.run()
	if got := f.backups(); len(got) != 1 || got[0].Kind != KindScheduled {
		t.Fatalf("backups = %+v, want one scheduled", got)
	}
	f.now = time.Date(2026, 12, 24, 3, 0, 30, 0, time.UTC)
	f.run()
	if n := len(f.backups()); n != 2 {
		t.Errorf("backups after 03:00 = %d, want 2", n)
	}
}

func TestFailedBackupIsRecordedAndRetriedAfterAnHour(t *testing.T) {
	f := newFixture(t)
	repair := f.breakRoot()
	if _, err := f.svc.Run(context.Background(), 0); err == nil {
		t.Fatal("Run hid the failure")
	}
	got := f.backups()
	if len(got) != 1 || got[0].Error == "" || got[0].FinishedAt.IsZero() || got[0].Succeeded() || len(got[0].SHA256) != 0 {
		t.Fatalf("backups = %+v, want one failed", got)
	}
	repair()
	f.now = f.now.Add(59 * time.Minute)
	f.run()
	if n := len(f.backups()); n != 1 {
		t.Fatalf("tried again too early: %d backups", n)
	}
	f.now = f.now.Add(time.Minute)
	f.run()
	if got := f.backups(); len(got) != 2 || !got[0].Succeeded() {
		t.Errorf("backups = %+v, want a good one", got)
	}
}

func TestManualBackupNeedsAStepUpAndRecordsWhoStartedIt(t *testing.T) {
	f := newFixture(t)
	id := f.approved()
	if n := len(f.backups()); n != 0 {
		t.Fatalf("%d backups before the confirmation", n)
	}
	b, err := f.svc.Create(context.Background(), f.actor(alice, id, "once"))
	if err != nil || b.Kind != KindManual || !b.Succeeded() {
		t.Fatalf("Create = %+v, %v", b, err)
	}
	again, err := f.svc.Create(context.Background(), f.actor(alice, id, "once"))
	if err != nil || again.ID != b.ID || !bytes.Equal(again.SHA256, b.SHA256) {
		t.Errorf("replay = %+v, %v, want backup %d", again, err, b.ID)
	}
	if _, err := f.svc.Create(context.Background(), f.actor(alice, id, "twice")); !errors.Is(err, errs.ErrStepUpRequired) {
		t.Errorf("used step-up: %v", err)
	}
	if n := len(f.folders()); n != 1 {
		t.Errorf("%d backup folders, want 1", n)
	}
	events := f.created()
	if len(events) != 1 {
		t.Fatalf("security events = %+v, want one", events)
	}
	e := events[0]
	if e.AccountID != 1 || e.AccountName != "alice" || e.TokenID != 7 || e.Interface != "api" || e.SourceIP != "192.0.2.7" || !strings.Contains(string(e.Details), `"kind":"manual"`) {
		t.Errorf("security event = %+v", e)
	}
	var n int
	if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM activity WHERE action = 'backup.create' AND actor_id = 1 AND token_id = 7 AND board_id IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Errorf("activity entries = %d, %v", n, err)
	}
}

func TestManualBackupFromAWebSessionRecordsTheSession(t *testing.T) {
	f := newFixture(t)
	id := f.approved()
	var session int64
	if err := f.st.Task.Reader.QueryRow(`SELECT max(id) FROM web_session`).Scan(&session); err != nil {
		t.Fatal(err)
	}
	p := alice
	p.TokenID, p.SessionID = 0, session
	if _, err := f.svc.Create(context.Background(), f.actor(p, id, "web")); err != nil {
		t.Fatal(err)
	}
	if e := f.created(); len(e) != 1 || e[0].SessionID != session || e[0].TokenID != 0 || e[0].SourceIP != "192.0.2.7" {
		t.Errorf("security events = %+v, want session %d", e, session)
	}
}

func TestAgentsAndWeakTokensAreRefused(t *testing.T) {
	f := newFixture(t)
	weak := alice
	weak.Scope = auth.ScopeNoAdmin
	for _, p := range []auth.Principal{robot, weak} {
		if _, err := f.svc.Create(context.Background(), f.actor(p, "", "k")); !errors.Is(err, errs.ErrForbidden) {
			t.Errorf("%s/%s Create = %v", p.Name, p.Scope, err)
		}
		if _, err := f.svc.List(context.Background(), p); !errors.Is(err, errs.ErrForbidden) {
			t.Errorf("%s/%s List = %v", p.Name, p.Scope, err)
		}
	}
}

func TestFailedManualBackupKeepsItsReplay(t *testing.T) {
	f := newFixture(t)
	id := f.approved()
	repair := f.breakRoot()
	defer repair()
	for range 2 {
		_, err := f.svc.Create(context.Background(), f.actor(alice, id, "once"))
		if d, _ := errs.DetailsOf(err); !errors.Is(err, errs.ErrInternal) || !strings.Contains(d.Reason, "failed") {
			t.Fatalf("Create = %v, want internal", err)
		}
	}
	if got := f.backups(); len(got) != 1 || got[0].Error == "" {
		t.Errorf("backups = %+v, want one failed", got)
	}
}

func TestBackupFinishesWhenTheCallerIsGone(t *testing.T) {
	f := newFixture(t)
	b, err := f.svc.begin(context.Background(), func(w *write.W) (Backup, error) {
		at, path := f.svc.location.free(f.now, KindManual)
		return insert(w, KindManual, at, path)
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if b, err = f.svc.complete(ctx, b); err != nil || !b.Succeeded() {
		t.Errorf("complete = %+v, %v", b, err)
	}
}

func TestEnsureRecent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first, err := f.svc.EnsureRecent(ctx, 24*time.Hour)
	if err != nil || first.Kind != KindPreClearout {
		t.Fatalf("first = %+v, %v", first, err)
	}
	f.now = f.now.Add(24 * time.Hour)
	same, err := f.svc.EnsureRecent(ctx, 24*time.Hour)
	if err != nil || same.ID != first.ID {
		t.Errorf("at 24 hours = %+v, %v, want backup %d", same, err, first.ID)
	}
	f.now = f.now.Add(time.Millisecond)
	second, err := f.svc.EnsureRecent(ctx, 24*time.Hour)
	if err != nil || second.ID == first.ID {
		t.Errorf("after 24 hours = %+v, %v, want a new backup", second, err)
	}
	if err := os.Remove(filepath.Join(second.Path, store.TaskFileName)); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Second)
	third, err := f.svc.EnsureRecent(ctx, 24*time.Hour)
	if err != nil || third.ID == second.ID {
		t.Errorf("with its files gone = %+v, %v, want a new backup", third, err)
	}
	repair := f.breakRoot()
	defer repair()
	if _, err := f.svc.EnsureRecent(ctx, 24*time.Hour); err == nil {
		t.Error("EnsureRecent hid a failed backup")
	}
}

func TestRecoverSettlesUnfinishedBackups(t *testing.T) {
	f := newFixture(t)
	good := f.take(KindManual)
	f.now = f.now.Add(time.Second)
	torn := f.take(KindScheduled)
	f.exec(`UPDATE backup SET finished_at = NULL, size_bytes = NULL, sha256 = NULL`)
	if err := os.Remove(filepath.Join(torn.Path, SumsFileName)); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := f.backups()
	if len(got) != 2 {
		t.Fatalf("backups = %+v", got)
	}
	if !got[1].Succeeded() || !bytes.Equal(got[1].SHA256, good.SHA256) || got[1].SizeBytes != good.SizeBytes {
		t.Errorf("complete backup = %+v, want %+v", got[1], good)
	}
	if got[0].Error != interrupted || got[0].FinishedAt.IsZero() {
		t.Errorf("torn backup = %+v", got[0])
	}
	if want := []string{filepath.Base(good.Path)}; !slices.Equal(f.folders(), want) {
		t.Errorf("folders = %v, want %v", f.folders(), want)
	}
}

func TestABackupKnowsItselfAfterARestore(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindManual)
	st := restored(t, b.Path)
	svc := New(st, write.New(st, time.Now), nil, f.dataDir, f.root)
	svc.Logger = f.svc.Logger
	if err := svc.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := svc.List(context.Background(), alice)
	if err != nil || len(got) != 1 || !got[0].Succeeded() || !bytes.Equal(got[0].SHA256, b.SHA256) {
		t.Errorf("backups after the restore = %+v, %v", got, err)
	}
	if len(f.folders()) != 1 {
		t.Error("the restored backup was deleted")
	}
}

type upgrades struct {
	*fixture
	stepBack time.Duration
}

func newUpgrades(t *testing.T) *upgrades {
	t.Helper()
	f := newFixture(t)
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	return &upgrades{fixture: f}
}

func (u *upgrades) start(migrations ...string) ([]Backup, error) {
	u.t.Helper()
	u.now = u.now.Add(time.Minute)
	dir := u.t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "store", "migrations", "task"))); err != nil {
		u.t.Fatal(err)
	}
	for i, sql := range migrations {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d_next.sql", 9001+i)), []byte(sql), 0o600); err != nil {
			u.t.Fatal(err)
		}
	}
	ctx, clock := context.Background(), func() time.Time { return u.now }
	hook := NewPreUpgrade(u.dataDir, u.root)
	hook.Now = clock
	st, err := store.Open(ctx, u.dataDir, store.Options{TaskMigrations: os.DirFS(dir), BeforeUpgrade: hook.Take})
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	u.now = u.now.Add(-u.stepBack)
	svc := New(st, write.New(st, clock), nil, u.dataDir, u.root)
	svc.Now = clock
	svc.Logger = u.svc.Logger
	if err := svc.RecordPreUpgrades(ctx, hook.Taken()); err != nil {
		u.t.Fatal(err)
	}
	backups, err := svc.List(ctx, alice)
	if err != nil {
		u.t.Fatal(err)
	}
	return backups, nil
}

func (u *upgrades) mustStart(migrations ...string) []Backup {
	u.t.Helper()
	backups, err := u.start(migrations...)
	if err != nil {
		u.t.Fatal(err)
	}
	return backups
}

func (u *upgrades) mustFail(migrations ...string) {
	u.t.Helper()
	if _, err := u.start(migrations...); err == nil {
		u.t.Fatal("the broken migration was accepted")
	}
}

const (
	later  = "CREATE TABLE later (id INTEGER) STRICT;"
	last   = "CREATE TABLE last (id INTEGER) STRICT;"
	broken = "THIS IS NOT SQL;"
)

func newTables(t *testing.T, b Backup) (n int) {
	t.Helper()
	info, err := store.InspectCopy(context.Background(), b.Path)
	if err != nil || info.SchemaVersion != b.SchemaVersion || info.InstanceUID != "uid" {
		t.Fatalf("InspectCopy = %+v, %v", info, err)
	}
	if _, err := verify(b.Path); err != nil {
		t.Errorf("reading the copy changed it: %v", err)
	}
	if err := restoredAny(t, b.Path).QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name IN ('later', 'last')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPreUpgradeBackup(t *testing.T) {
	u := newUpgrades(t)
	if got := u.mustStart(); len(got) != 0 || len(u.folders()) != 0 {
		t.Fatalf("a backup without pending migrations: %+v, %v", got, u.folders())
	}
	taken := u.now.Add(time.Minute)
	for range 3 {
		u.mustFail(broken)
	}
	if n := len(u.folders()); n != 1 {
		t.Fatalf("%d folders after three failed starts, want 1", n)
	}
	got := u.mustStart(later)
	if len(got) != 1 || got[0].Kind != KindPreUpgrade || !got[0].Succeeded() || got[0].SchemaVersion >= 9001 || got[0].SchemaVersion < 1 || got[0].Epoch != 3 || !got[0].StartedAt.Equal(taken) {
		t.Fatalf("backups = %+v", got)
	}
	if n := newTables(t, got[0]); n != 0 {
		t.Errorf("the backup has %d new tables, want the state before the upgrade", n)
	}
	if again := u.mustStart(later); len(again) != 1 {
		t.Errorf("a start without an upgrade changed the backups: %+v", again)
	}
}

func TestPreUpgradeBackupsOfFailedStartsAreListedAndPruned(t *testing.T) {
	u := newUpgrades(t)
	for range 2 {
		u.mustFail(later, broken)
	}
	if n := len(u.folders()); n != 2 {
		t.Fatalf("%d folders, want the original and the half-upgraded state", n)
	}
	got := u.mustStart(later, last)
	if len(got) != 2 || got[0].SchemaVersion != 9001 || got[1].SchemaVersion >= 9001 || !got[0].Succeeded() || !got[1].Succeeded() {
		t.Fatalf("backups = %+v, want the half-upgraded and the original state", got)
	}
	if a, b := newTables(t, got[0]), newTables(t, got[1]); a != 1 || b != 0 {
		t.Errorf("new tables = %d and %d, want 1 and 0", a, b)
	}

	u = newUpgrades(t)
	st, err := store.Open(context.Background(), u.dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Task.Writer.Exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '1', 1)`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	for range 2 {
		u.mustFail(later, broken)
	}
	if got := u.mustStart(later, last); len(got) != 1 || got[0].SchemaVersion != 9001 || len(u.folders()) != 1 {
		t.Errorf("with backup_keep 1: %+v, folders %v", got, u.folders())
	}
}

func TestPreUpgradeBackupIsKeptWhenTheClockStepsBack(t *testing.T) {
	for name, failFirst := range map[string]bool{"new": false, "reused": true} {
		t.Run(name, func(t *testing.T) {
			u := newUpgrades(t)
			setKeep := "INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '1', 1);"
			first := u.mustStart(setKeep)
			u.now = u.now.Add(8 * time.Hour)
			if failFirst {
				u.mustFail(setKeep, broken)
			}
			u.stepBack = 8 * time.Hour
			got := u.mustStart(setKeep, later)
			if len(first) != 1 || len(got) != 1 || got[0].SchemaVersion != 9001 || got[0].ID == first[0].ID {
				t.Fatalf("backups = %+v after %+v, want only the one before the last upgrade", got, first)
			}
			if _, err := verify(got[0].Path); err != nil {
				t.Errorf("the backup before the last upgrade is gone: %v", err)
			}
		})
	}
}

func TestAPreUpgradeBackupRecordedLateKeepsItsAge(t *testing.T) {
	for _, keep := range []int{1, 14} {
		t.Run(fmt.Sprintf("keep %d", keep), func(t *testing.T) {
			u := newUpgrades(t)
			taken := u.now.Add(time.Minute)
			u.mustFail(broken)
			older := u.folders()[0]
			file := filepath.Join(u.root, older, store.TaskFileName)
			aside := filepath.Join(t.TempDir(), "aside")
			if err := os.Rename(file, aside); err != nil {
				t.Fatal(err)
			}
			setKeep := fmt.Sprintf("INSERT INTO instance_setting (key, value, updated_at) VALUES ('backup_keep', '%d', 1);", keep)
			got := u.mustStart(setKeep)
			if len(got) != 1 || filepath.Base(got[0].Path) == older {
				t.Fatalf("backups = %+v, want only the newer one", got)
			}
			newer := got[0]
			if err := os.Rename(aside, file); err != nil {
				t.Fatal(err)
			}
			got = u.mustStart(setKeep)
			if len(got) != min(keep, 2) || got[0].ID != newer.ID {
				t.Fatalf("backups = %+v, want backup %d first", got, newer.ID)
			}
			if _, err := verify(newer.Path); err != nil {
				t.Errorf("the newer backup is gone: %v", err)
			}
			if keep > 1 && (filepath.Base(got[1].Path) != older || !got[1].StartedAt.Equal(taken)) {
				t.Errorf("older backup = %+v, want %s taken at %s", got[1], older, taken)
			}
		})
	}
}

func TestPreUpgradeFoldersThatCannotBeReadAreLogged(t *testing.T) {
	f := newFixture(t)
	name := "20261223T120000.000Z-pre_upgrade"
	if err := os.MkdirAll(filepath.Join(f.root, name, SumsFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	f.svc.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	if err := f.svc.RecordPreUpgrades(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), name) || len(f.backups()) != 0 || len(f.folders()) != 1 {
		t.Errorf("logs = %q, backups %+v, folders %v", logs.String(), f.backups(), f.folders())
	}
}

func TestDamagedPreUpgradeBackupIsNotReused(t *testing.T) {
	for name, damage := range map[string]func(path string) error{
		"missing":   os.Remove,
		"truncated": func(path string) error { return os.Truncate(path, 100) },
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpgrades(t)
			u.mustFail(broken)
			damaged := u.folders()[0]
			if err := damage(filepath.Join(u.root, damaged, store.TaskFileName)); err != nil {
				t.Fatal(err)
			}
			got := u.mustStart(later)
			if len(got) != 1 || filepath.Base(got[0].Path) == damaged {
				t.Fatalf("backups = %+v, want only a new one", got)
			}
			if _, err := verify(got[0].Path); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestPreUpgradeBackupOfAnotherInstanceIsLeftAlone(t *testing.T) {
	u := newUpgrades(t)
	u.mustFail(broken)
	st, err := store.Open(context.Background(), u.dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Task.Writer.Exec(`UPDATE instance SET instance_uid = 'other'`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if got := u.mustStart(); len(got) != 0 || len(u.folders()) != 1 {
		t.Errorf("backups = %+v, folders %v", got, u.folders())
	}
}

func TestIncompletePreUpgradeFolders(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	for _, c := range []struct {
		name string
		root string
		want int
	}{
		{"inside the data folder", filepath.Join(dataDir, "backups"), 0},
		{"a shared folder keeps the recent one", t.TempDir(), 1},
	} {
		for _, at := range []time.Time{now.Add(-time.Hour), now.Add(-24 * time.Hour)} {
			if err := os.MkdirAll(filepath.Join(c.root, at.Format(timestamp)+"-pre_upgrade"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if complete, err := (location{dataDir: dataDir, root: c.root}).preUpgrades(now); err != nil || len(complete) != 0 {
			t.Errorf("%s: complete = %v, %v", c.name, complete, err)
		}
		if left, err := os.ReadDir(c.root); err != nil || len(left) != c.want {
			t.Errorf("%s: %d folders left (%v), want %d", c.name, len(left), err, c.want)
		}
	}
}

func TestRecoverKeepsABackupItCannotReadNow(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindManual)
	f.exec(`UPDATE backup SET finished_at = NULL, size_bytes = NULL, sha256 = NULL`)
	moved := f.root + "-offline"
	if err := os.Rename(f.root, moved); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.backups(); len(got) != 1 || !got[0].FinishedAt.IsZero() {
		t.Errorf("while the folder is offline: %+v, want it unfinished", got)
	}
	if err := os.Rename(moved, f.root); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.backups(); len(got) != 1 || !got[0].Succeeded() || !bytes.Equal(got[0].SHA256, b.SHA256) {
		t.Errorf("once it is back: %+v", got)
	}
}

func TestOnlyDefiniteDamageCountsAsIncomplete(t *testing.T) {
	l := location{root: t.TempDir()}
	for _, c := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("x: %w", errMismatch), true},
		{fmt.Errorf("x: %w", fs.ErrNotExist), true},
		{fs.ErrPermission, false},
		{errors.New("the file is locked"), false},
	} {
		if got := l.incomplete(c.err); got != c.want {
			t.Errorf("incomplete(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

func TestPreUpgradeFailureStopsTheUpgrade(t *testing.T) {
	f := newFixture(t)
	defer f.breakRoot()()
	hook := NewPreUpgrade(f.dataDir, f.root)
	if err := hook.Take(context.Background()); err == nil || !strings.Contains(err.Error(), f.root) {
		t.Errorf("Take = %v, want an error that names %s", err, f.root)
	}
}
