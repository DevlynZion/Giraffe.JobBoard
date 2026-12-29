package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

func TestAStopRequestEndsTheInstance(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	p, found, err := ReadProcess(dir)
	if err != nil || !found || p.PID != os.Getpid() || p.Port != r.running.Port {
		t.Fatalf("ReadProcess = %+v, %v, %v", p, found, err)
	}
	if started, err := proc.StartTime(os.Getpid()); err != nil || !p.StartedAt.Equal(started) {
		t.Errorf("recorded start time %v, want %v, %v", p.StartedAt, started, err)
	}
	if err := RequestStop(dir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		used, err := InUse(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !used {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the instance did not stop")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := r.stop(); err != nil {
		t.Errorf("Run after a stop request = %v", err)
	}
	wantNoProcessFiles(t, dir)
}

func TestTheLockHolderClearsWhatACrashLeft(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
		t.Fatal(err)
	}
	leave := func() {
		if err := writeProcess(dir, 7744); err != nil {
			t.Fatal(err)
		}
		if err := RequestStop(dir); err != nil {
			t.Fatal(err)
		}
	}
	leave()
	if used, err := InUse(dir); used || err != nil {
		t.Fatalf("InUse = %v, %v", used, err)
	}
	wantNoProcessFiles(t, dir)

	leave()
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	time.Sleep(3 * stopPollInterval)
	getHealthz(t, r.running.Port)
}

func TestReadProcessIgnoresAnUnfinishedFile(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{"", `{"pid":`, `{"pid":0,"port":7744}`, `{"pid":7}`} {
		if err := os.WriteFile(filepath.Join(dir, ProcessFileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if p, found, err := ReadProcess(dir); found || err != nil {
			t.Errorf("%q = %+v, %v, %v", body, p, found, err)
		}
	}
}

func TestReadProcessAcceptsAFileWithoutAStartTime(t *testing.T) {
	unreadable := func(int) (time.Time, error) { return time.Now(), errors.New("this process cannot be inspected") }
	written, err := json.Marshal(ownProcess(7744, unreadable))
	if err != nil {
		t.Fatal(err)
	}
	older := fmt.Sprintf(`{"pid":%d,"port":7744}`, os.Getpid())
	if string(written) != older {
		t.Errorf("without a readable start time the file holds %s, want %s", written, older)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ProcessFileName), []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, found, err := ReadProcess(dir); err != nil || !found || p != (Process{PID: os.Getpid(), Port: 7744}) {
		t.Errorf("ReadProcess = %+v, %v, %v", p, found, err)
	}
}

func wantNoProcessFiles(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{ProcessFileName, StopFileName} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", name, err)
		}
	}
}
