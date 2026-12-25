package instance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/export"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestMovingARunningInstanceToAnother(t *testing.T) {
	ctx := context.Background()
	source := newRestoreFixture(t)
	source.claim(source.robot, source.create("Moved"))
	out := filepath.Join(t.TempDir(), "out")
	exported, err := Export(ctx, source.dir, "", out, "test")
	if err != nil || exported.Path != out {
		t.Fatalf("Export = %+v, %v", exported, err)
	}

	target := &restoreFixture{t: t, dir: filepath.Join(t.TempDir(), "inst")}
	target.start()
	if _, err := Import(ctx, target.dir, out, "test"); contract.CodeOf(err) != contract.Conflict || !strings.Contains(err.Error(), "nothing was imported") {
		t.Errorf("import into a running instance: %v, want a conflict", err)
	}
	if _, err := SetMaintenance(ctx, target.dir, true, "test"); err != nil {
		t.Fatal(err)
	}
	imported, err := Import(ctx, target.dir, out, "test")
	if err != nil || imported.Rows["ticket"] != 1 {
		t.Fatalf("import in maintenance mode: %+v, %v", imported, err)
	}
	zion, err := target.accounts.GetByName(ctx, "zion")
	if err != nil {
		t.Fatal(err)
	}
	target.zion = source.zion
	target.zion.AccountID = zion.ID
	if tk := target.show("GJ-1"); tk.Title != "Moved" || tk.Claim == nil || tk.Claim.Holder != "robot" {
		t.Errorf("the ticket on the target = %+v", tk)
	}
	target.stop()
	if _, err := Import(ctx, target.dir, out, "test"); contract.CodeOf(err) != contract.Conflict || !strings.Contains(err.Error(), "GJ is or was used") {
		t.Errorf("the second import: %v, want the key refused", err)
	}
}

func TestImportIntoAStoppedInstance(t *testing.T) {
	ctx := context.Background()
	source := newRestoreFixture(t)
	source.create("Moved")
	source.stop()
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Export(ctx, source.dir, "GJ", out, "test"); err != nil {
		t.Fatal(err)
	}
	target := &restoreFixture{t: t, dir: filepath.Join(t.TempDir(), "inst")}
	target.start()
	target.stop()
	unlock, err := tryLockDataDir(target.dir)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Import(cancelled, target.dir, out, "test"); err == nil {
		t.Error("an import while another command holds the lock succeeded")
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(ctx, target.dir, out, "test"); err != nil {
		t.Fatal(err)
	}
	if used, err := InUse(target.dir); err != nil || used {
		t.Errorf("the lock is still held: %v, %v", used, err)
	}
}

func TestExportAndImportNeedAnInstance(t *testing.T) {
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "none")
	if _, err := Export(ctx, missing, "", filepath.Join(t.TempDir(), "out"), "test"); err == nil {
		t.Error("exported a missing data folder")
	}
	if _, err := Import(ctx, missing, t.TempDir(), "test"); err == nil || errors.Is(err, export.ErrNotInMaintenance) {
		t.Errorf("import into a missing data folder: %v", err)
	}
}

func TestABackupLetsAnInterruptedImportRunAgain(t *testing.T) {
	ctx := context.Background()
	source := newRestoreFixture(t)
	source.create("Moved")
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Export(ctx, source.dir, "GJ", out, "test"); err != nil {
		t.Fatal(err)
	}
	target := &restoreFixture{t: t, dir: filepath.Join(t.TempDir(), "inst")}
	target.start()
	target.stop()
	b, err := TakeBackup(ctx, target.dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, target.dir, store.Options{AppVersion: "test", ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	err = st.SecurityWrite(ctx, func(sec *store.Security) error {
		_, err := sec.EnsureHighWater(ctx, "GJ", store.CounterTicket, 1)
		return err
	})
	if err := errors.Join(err, st.Close()); err != nil {
		t.Fatal(err)
	}
	refused := func(when string) {
		t.Helper()
		if _, err := Import(ctx, target.dir, out, "test"); contract.CodeOf(err) != contract.Conflict || !strings.Contains(err.Error(), "GJ is or was used") {
			t.Errorf("%s: %v, want the key refused", when, err)
		}
	}
	refused("after the crash")
	if _, err := Restore(ctx, target.dir, b.Path, "test"); err != nil {
		t.Fatal(err)
	}
	refused("after a restore that keeps security.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		path := filepath.Join(target.dir, store.SecurityFileName+suffix)
		if err := os.Rename(path, filepath.Join(t.TempDir(), "moved")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if _, err := Restore(ctx, target.dir, b.Path, "test"); err != nil {
		t.Fatal(err)
	}
	if imported, err := Import(ctx, target.dir, out, "test"); err != nil || imported.Rows["ticket"] != 1 {
		t.Errorf("import after restoring both databases = %+v, %v", imported, err)
	}
}
