package instance

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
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

func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := os.DirFS(dir)
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			files[path] = "folder"
			return nil
		}
		body, err := fs.ReadFile(root, path)
		files[path] = string(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func stoppedInstanceWithBackup(t *testing.T) (dir, backupDir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "inst")
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0), Name: "Home"}).stop(); err != nil {
		t.Fatal(err)
	}
	taken, err := TakeBackup(context.Background(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	return dir, taken.Path
}

func TestInspectLeavesABackupRestorable(t *testing.T) {
	ctx := context.Background()
	dir, backupDir := stoppedInstanceWithBackup(t)
	before := folderFiles(t, backupDir)
	_, err := Inspect(ctx, backupDir, "test")
	if !errors.Is(err, ErrBackupFolder) || !strings.Contains(err.Error(), `jobboard server restore "`+backupDir+`"`) {
		t.Errorf("Inspect of a backup: %v", err)
	}
	if !maps.Equal(before, folderFiles(t, backupDir)) {
		t.Error("Inspect changed the backup")
	}
	if _, err := Restore(ctx, dir, backupDir, "test"); err != nil {
		t.Fatalf("Restore after Inspect: %v", err)
	}
	if status, err := Inspect(ctx, dir, "test"); err != nil || status.Name != "Home" || status.Epoch != 2 {
		t.Errorf("Inspect of the restored instance: %+v, %v", status, err)
	}
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
		t.Errorf("start of the restored instance: %v", err)
	}
}

func TestNoHostCommandOpensABackupAsDataFolder(t *testing.T) {
	_, backupDir := stoppedInstanceWithBackup(t)
	for name, call := range map[string]func(ctx context.Context, dir string) error{
		"Run": func(ctx context.Context, dir string) error {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			return Run(ctx, Config{DataDir: dir, Port: portPtr(0), AppVersion: "test", Stdout: io.Discard, Logger: quietLogger(), Ready: func(Running) { cancel() }})
		},
		"Inspect": func(ctx context.Context, dir string) error {
			_, err := Inspect(ctx, dir, "test")
			return err
		},
		"TakeBackup": func(ctx context.Context, dir string) error {
			_, err := TakeBackup(ctx, dir, "test")
			return err
		},
		"Restore": func(ctx context.Context, dir string) error {
			_, err := Restore(ctx, dir, backupDir, "test")
			return err
		},
		"SetMaintenance": func(ctx context.Context, dir string) error {
			_, err := SetMaintenance(ctx, dir, true, "test")
			return err
		},
		"IssueRecoveryCode": func(ctx context.Context, dir string) error {
			_, err := IssueRecoveryCode(ctx, dir, "zion", "test")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			renamed := filepath.Join(t.TempDir(), "renamed")
			if err := os.CopyFS(renamed, os.DirFS(backupDir)); err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{renamed, backupDir} {
				before := folderFiles(t, dir)
				if err := call(context.Background(), dir); !errors.Is(err, ErrBackupFolder) {
					t.Errorf("in %s: %v, want ErrBackupFolder", dir, err)
				}
				if !maps.Equal(before, folderFiles(t, dir)) {
					t.Errorf("%s was changed", dir)
				}
			}
		})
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
