package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func (f *fixture) close() {
	f.t.Helper()
	if err := f.st.Close(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) restore(dir string) Restore {
	return Restore{DataDir: dir, Root: f.root, AppVersion: "test", StartEpoch: func(_ context.Context, st *store.Store, _ string) error {
		_, err := st.Task.Writer.Exec(`UPDATE instance SET epoch = epoch + 1`)
		return err
	}}
}

func (f *fixture) mustRestore(dir, from string) {
	f.t.Helper()
	if _, err := f.restore(dir).Run(context.Background(), from); err != nil {
		f.t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, stagingDirName)); err == nil {
		f.t.Error("the staging folder is still there")
	}
}

func (f *fixture) wantTitles(dir, want string, epoch int64) {
	f.t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{ExistingOnly: true})
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var titles string
	var got int64
	if err := st.Task.Reader.QueryRow(`SELECT (SELECT group_concat(title) FROM ticket), epoch FROM instance`).Scan(&titles, &got); err != nil {
		f.t.Fatal(err)
	}
	if titles != want || got != epoch {
		f.t.Errorf("tickets %q in epoch %d, want %q in %d", titles, got, want, epoch)
	}
}

func (f *fixture) lateChange() {
	f.exec(`INSERT INTO ticket (board_id, number, title, rank, created_at, updated_at) VALUES (1, 2, 'Late', 'b', 1, 1)`)
}

func TestRestoreReplacesTheTaskStoreAndKeepsTheSecurityStore(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindScheduled)
	f.lateChange()
	err := f.st.SecurityWrite(context.Background(), func(sec *store.Security) error {
		return sec.AppendEvent(context.Background(), store.SecurityEvent{At: f.now, Event: "late"})
	})
	if err != nil {
		t.Fatal(err)
	}
	f.close()
	f.mustRestore(f.dataDir, filepath.Base(b.Path))
	f.wantTitles(f.dataDir, "Giraffe feeding", 4)
	st, err := store.Open(context.Background(), f.dataDir, store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var events int
	if err := errors.Join(st.Security.Reader.QueryRow(`SELECT COUNT(*) FROM security_event WHERE event = 'late'`).Scan(&events), st.Close()); err != nil || events != 1 {
		t.Errorf("%d late security events (%v), want 1", events, err)
	}
	if _, err := verify(b.Path); err != nil {
		t.Errorf("the restore changed the backup: %v", err)
	}
	f.mustRestore(f.dataDir, b.Path)
}

func TestRestoreIntoAnEmptyFolderTakesBothStores(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindManual)
	dir := t.TempDir()
	f.mustRestore(dir, b.Path)
	f.wantTitles(dir, "Giraffe feeding", 4)
}

func TestRestoreReplacesADamagedTaskStore(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindManual)
	f.close()
	if err := os.WriteFile(filepath.Join(f.dataDir, store.TaskFileName), []byte(strings.Repeat("broken", 2000)), 0o600); err != nil {
		t.Fatal(err)
	}
	f.mustRestore(f.dataDir, b.Path)
	f.wantTitles(f.dataDir, "Giraffe feeding", 4)
}

func TestARefusedRestoreLeavesTheTaskStore(t *testing.T) {
	f := newFixture(t)
	b := f.take(KindManual)
	f.lateChange()
	if _, err := f.restore(f.dataDir).Run(context.Background(), b.Path); !errors.Is(err, store.ErrInUse) {
		t.Errorf("restore while the stores are open = %v, want ErrInUse", err)
	}
	f.close()

	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.CopyFS(broken, os.DirFS(b.Path)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, store.TaskFileName), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, from := range map[string]string{
		"damaged":    broken,
		"incomplete": t.TempDir(),
		"a file":     filepath.Join(b.Path, store.TaskFileName),
	} {
		if _, err := f.restore(f.dataDir).Run(context.Background(), from); !errors.Is(err, ErrNotABackup) {
			t.Errorf("%s: %v, want ErrNotABackup", name, err)
		}
	}
	if _, err := f.restore(f.dataDir).Run(context.Background(), filepath.Join(broken, "missing")); err == nil {
		t.Error("a missing backup was restored")
	}
	failing := f.restore(f.dataDir)
	failed := errors.New("no epoch")
	failing.StartEpoch = func(context.Context, *store.Store, string) error { return failed }
	if _, err := failing.Run(context.Background(), b.Path); !errors.Is(err, failed) {
		t.Errorf("failed epoch = %v", err)
	}
	f.wantTitles(f.dataDir, "Giraffe feeding,Late", 3)

	other := newFixture(t)
	other.exec(`UPDATE instance SET instance_uid = 'other'`)
	theirs := other.take(KindManual)
	if _, err := f.restore(f.dataDir).Run(context.Background(), theirs.Path); !errors.Is(err, ErrOtherInstance) {
		t.Errorf("another instance's backup = %v, want ErrOtherInstance", err)
	}
	f.wantTitles(f.dataDir, "Giraffe feeding,Late", 3)
}
