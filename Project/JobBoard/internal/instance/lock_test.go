package instance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func pollInLoop(t *testing.T, pause time.Duration, poll func() error) {
	t.Helper()
	stop := make(chan struct{})
	var polling sync.WaitGroup
	polling.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(pause):
			}
			if err := poll(); err != nil {
				t.Errorf("poll: %v", err)
				return
			}
		}
	})
	t.Cleanup(func() {
		close(stop)
		polling.Wait()
	})
}

func setLockWait(t *testing.T, wait time.Duration) {
	t.Helper()
	old := lockWait
	lockWait = wait
	t.Cleanup(func() { lockWait = old })
}

func holdLock(t *testing.T, dir string) (release func()) {
	t.Helper()
	unlock, err := filelock.TryLock(filepath.Join(dir, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { _ = unlock() })
	t.Cleanup(release)
	return release
}

func newStoppedInstance(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "inst")
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0), Name: "Home"}).stop(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPollingNeverMakesRunRestoreOrBackupFail(t *testing.T) {
	setLockWait(t, time.Minute)
	ctx := context.Background()
	for name, poll := range map[string]struct {
		pause time.Duration
		check func(dir string) error
	}{
		"InUse":   {0, func(dir string) error { _, err := InUse(dir); return err }},
		"Inspect": {100 * time.Millisecond, func(dir string) error { _, err := Inspect(ctx, dir, "test"); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newStoppedInstance(t)
			taken, err := TakeBackup(ctx, dir, "test")
			if err != nil {
				t.Fatal(err)
			}
			pollInLoop(t, poll.pause, func() error { return poll.check(dir) })
			for range 3 {
				if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
					t.Fatalf("run: %v", err)
				}
				if _, err := Restore(ctx, dir, taken.Path, "test"); err != nil {
					t.Fatalf("restore: %v", err)
				}
				if _, err := TakeBackup(ctx, dir, "test"); err != nil {
					t.Fatalf("backup: %v", err)
				}
			}
		})
	}
}

func TestAShortProbeDelaysRunRestoreAndBackup(t *testing.T) {
	ctx := context.Background()
	dir := newStoppedInstance(t)
	taken, err := TakeBackup(ctx, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func(t *testing.T) error{
		"run":     func(t *testing.T) error { return startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop() },
		"restore": func(_ *testing.T) error { _, err := Restore(ctx, dir, taken.Path, "test"); return err },
		"backup":  func(_ *testing.T) error { _, err := TakeBackup(ctx, dir, "test"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			time.AfterFunc(2*lockRetryInterval, holdLock(t, dir))
			if err := call(t); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestProbesDoNotTakeEachOtherForAnInstance(t *testing.T) {
	dir := newStoppedInstance(t)
	release := holdLock(t, dir)
	time.AfterFunc(probeInterval, release)
	if used, err := InUse(dir); used || err != nil {
		t.Errorf("InUse during a short probe = %v, %v", used, err)
	}
}

func TestAServingInstanceRefusesWithoutAWait(t *testing.T) {
	setLockWait(t, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "inst")
	startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	for name, call := range map[string]func() error{
		"run":     func() error { return Run(ctx, Config{DataDir: dir, Port: portPtr(0), Logger: quietLogger()}) },
		"restore": func() error { _, err := Restore(ctx, dir, "b", "test"); return err },
		"backup":  func() error { _, err := TakeBackup(ctx, dir, "test"); return err },
	} {
		if err := call(); !errors.Is(err, ErrRunning) {
			t.Errorf("%s = %v, want ErrRunning", name, err)
		}
	}
}

func TestALockThatNobodyServesIsWaitedForUntilTheLimit(t *testing.T) {
	dir := newStoppedInstance(t)
	release := holdLock(t, dir)
	run := func(ctx context.Context) error {
		return Run(ctx, Config{DataDir: dir, Port: portPtr(0), Logger: quietLogger()})
	}

	const limit = 200 * time.Millisecond
	setLockWait(t, limit)
	started := time.Now()
	if err := run(context.Background()); !errors.Is(err, ErrRunning) || time.Since(started) < limit {
		t.Errorf("run = %v after %v, want ErrRunning after %v", err, time.Since(started), limit)
	}

	setLockWait(t, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if err := run(ctx); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrRunning) {
		t.Errorf("a cancelled run = %v", err)
	}

	time.AfterFunc(limit, release)
	startRun(t, Config{DataDir: dir, Port: portPtr(0)})
}

func TestALeftoverProcessFileDoesNotEndTheWait(t *testing.T) {
	dir := newStoppedInstance(t)
	release := holdLock(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ProcessFileName), []byte(`{"pid":2147483646,"port":7744}`), 0o600); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(3*lockRetryInterval, release)
	startRun(t, Config{DataDir: dir, Port: portPtr(0)})
}

func TestInspectLeavesTheStoresAloneWhenNobodyServes(t *testing.T) {
	dir := newStoppedInstance(t)
	file, _, err := ReadFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	holdLock(t, dir)
	for _, name := range []string{store.TaskFileName, store.SecurityFileName} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not a database, so opening it fails"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := HostStatus{DataDir: dir, Address: hostAddress(file.Listen), InUse: true}
	if got, err := Inspect(context.Background(), dir, "test"); err != nil || got != want {
		t.Errorf("Inspect = %+v, %v, want %+v", got, err, want)
	}
}

func TestInspectLeavesNoLockFileInAnotherFolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := Inspect(context.Background(), dir, "test"); !errors.Is(err, store.ErrNoStores) {
		t.Errorf("Inspect = %v, want ErrNoStores", err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("the folder holds %v, %v", left, err)
	}
}

func TestRestoreWaitsForAReaderOfTheStores(t *testing.T) {
	ctx := context.Background()
	dir := newStoppedInstance(t)
	taken, err := TakeBackup(ctx, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := store.Open(ctx, dir, store.Options{AppVersion: "test", ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	closeReader := sync.OnceValue(reader.Close)
	t.Cleanup(func() { _ = closeReader() })

	setLockWait(t, 0)
	if _, err := Restore(ctx, dir, taken.Path, "test"); !errors.Is(err, ErrRunning) || !errors.Is(err, store.ErrInUse) {
		t.Fatalf("restore after the limit = %v, want ErrRunning", err)
	}
	setLockWait(t, 30*time.Second)
	time.AfterFunc(2*lockRetryInterval, func() { _ = closeReader() })
	if _, err := Restore(ctx, dir, taken.Path, "test"); err != nil {
		t.Errorf("restore while a reader finishes: %v", err)
	}
}

func TestWriteFileWaitsForAReader(t *testing.T) {
	dir := newStoppedInstance(t)
	reader, err := os.OpenInRoot(dir, FileName)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	time.AfterFunc(5*readerInterval, func() { closed <- reader.Close() })
	if err := WriteFile(dir, File{Profile: "solo", Listen: Listen{Host: "localhost", Port: 7750}}); err != nil {
		t.Error(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if file, _, err := ReadFile(dir); err != nil || file.Listen.Port != 7750 {
		t.Errorf("instance.json = %+v, %v", file, err)
	}
}
