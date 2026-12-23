package instance

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestInspectAndTakeBackup(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0), Name: "Home"})
	status, err := Inspect(ctx, dir, "test")
	if err != nil || !status.InUse || status.Name != "Home" || status.UID == "" || status.Epoch != 1 || status.LastBackup != nil ||
		status.Address != hostAddress(Listen{Host: "localhost", Port: r.running.Port}) {
		t.Fatalf("running: %+v, %v", status, err)
	}
	if _, err := TakeBackup(ctx, dir, "test"); !errors.Is(err, ErrRunning) {
		t.Fatalf("backup while running: %v", err)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}

	taken, err := TakeBackup(ctx, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	status, err = Inspect(ctx, dir, "test")
	if err != nil || status.InUse || status.LastBackup == nil || status.LastBackup.Path != taken.Path {
		t.Errorf("stopped: %+v, %v, want the backup in %s", status, err, taken.Path)
	}

	if _, err := SetMaintenance(ctx, dir, true, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := TakeBackup(ctx, dir, "test"); contract.CodeOf(err) != contract.Maintenance {
		t.Errorf("backup in maintenance mode: %v", err)
	}
	if status, err := Inspect(ctx, dir, "test"); err != nil || !status.Maintenance {
		t.Errorf("maintenance: %+v, %v", status, err)
	}
}

func TestHostCommandsNeedAnInstanceDataFolder(t *testing.T) {
	ctx := context.Background()
	unstarted := t.TempDir()
	st, err := store.Open(ctx, unstarted, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func(dir string) error{
		"Inspect":    func(dir string) error { _, err := Inspect(ctx, dir, "test"); return err },
		"TakeBackup": func(dir string) error { _, err := TakeBackup(ctx, dir, "test"); return err },
	} {
		if err := call(" "); !errors.Is(err, ErrNoDataDir) {
			t.Errorf("%s without a folder: %v", name, err)
		}
		if err := call(filepath.Join(unstarted, "missing")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s in a missing folder: %v", name, err)
		}
		if err := call(t.TempDir()); !errors.Is(err, store.ErrNoStores) {
			t.Errorf("%s in another folder: %v", name, err)
		}
		if err := call(unstarted); contract.CodeOf(err) != contract.NotFound {
			t.Errorf("%s before the first start: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(unstarted, BackupsDirName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused backup left a folder: %v", err)
	}
}

func TestHostAddress(t *testing.T) {
	for want, listen := range map[string]Listen{
		"http://localhost:7744": {},
		"http://127.0.0.1:80":   {Host: "127.0.0.1", Port: 80},
		"http://[::1]:7745":     {Host: "::1", Port: 7745},
	} {
		if got := hostAddress(listen); got != want {
			t.Errorf("hostAddress(%+v) = %q, want %q", listen, got, want)
		}
	}
}
