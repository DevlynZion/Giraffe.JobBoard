package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
)

func TestServerStatusOfARunningInstance(t *testing.T) {
	dir, port := startInstance(t)
	c := newTestCLI(t)
	address := fmt.Sprintf("http://localhost:%d", port)
	c.want([]string{"server", "status", "--data-dir", dir}, 0,
		"Home: running at "+address+"\nprofile: solo\nepoch: 1\nmaintenance: off\nlast backup: none\ndata folder: "+dir+"\n", "")

	if code, _, stderr := c.run("server", "maintenance", "on", "--data-dir", dir); code != 0 {
		t.Fatalf("maintenance on: %d, %q", code, stderr)
	}
	quoted, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.want([]string{"server", "status", "--data-dir", dir, "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"state":"running","name":"Home","address":"`+address+`","profile":"solo","epoch":1,"maintenance":true,"data_dir":`+string(quoted)+"}}\n", "")
}

func TestServerStatusOfAStoppedInstance(t *testing.T) {
	c := newTestCLI(t)
	dir := filepath.Join(c.home, "instances", "default")
	if code, _, stderr := c.run("server", "status"); code != 1 || !strings.Contains(stderr, "data folder") {
		t.Errorf("no data folder: %d, %q", code, stderr)
	}
	newMaintenanceDataDir(t, dir, true)
	const stopped = "Home: not running (address when it runs: http://localhost:7744)\nprofile: solo\nepoch: 1\nmaintenance: off\nlast backup: "
	c.want([]string{"server", "status"}, 0, stopped+"none\ndata folder: "+dir+"\n", "")

	if code, _, stderr := c.run("server", "backup"); code != 0 {
		t.Fatalf("backup: %d, %q", code, stderr)
	}
	code, stdout, stderr := c.run("server", "status")
	if code != 0 || !strings.HasPrefix(stdout, stopped+"20") || !strings.Contains(stdout, " (manual) in "+filepath.Join(dir, "backups")) || stderr != "" {
		t.Errorf("after a backup: %d, %q, %q", code, stdout, stderr)
	}
}

func TestServerStatusTellsAnotherInstanceAtItsAddressApart(t *testing.T) {
	_, port := startInstance(t)
	c := newTestCLI(t)
	dir := t.TempDir()
	newMaintenanceDataDir(t, dir, true)
	if err := instance.WriteFile(dir, instance.File{Profile: "solo", Listen: instance.Listen{Host: "localhost", Port: port}}); err != nil {
		t.Fatal(err)
	}
	unlock, err := filelock.TryLock(filepath.Join(dir, instance.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unlock() })
	process := fmt.Sprintf(`{"pid":%d,"port":%d}`, os.Getpid(), port)
	if err := os.WriteFile(filepath.Join(dir, instance.ProcessFileName), []byte(process), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := c.run("server", "status", "--data-dir", dir, "--json"); code != 0 || !strings.Contains(stdout, `"state":"not_answering"`) || stderr != "" {
		t.Errorf("status: %d, %q, %q", code, stdout, stderr)
	}
	if code, stdout, stderr := c.run("server", "backup", "--data-dir", dir); code != 10 || stdout != "" || !strings.Contains(stderr, "does not answer at http://localhost:") {
		t.Errorf("backup: %d, %q, %q", code, stdout, stderr)
	}
}

func TestServerStatusWhileNobodyServes(t *testing.T) {
	c := newTestCLI(t)
	dir := t.TempDir()
	newMaintenanceDataDir(t, dir, true)
	unlock, err := filelock.TryLock(filepath.Join(dir, instance.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unlock() })
	quoted, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.want([]string{"server", "status", "--data-dir", dir}, 0,
		"the data folder is in use, but the instance does not answer at http://localhost:7744; it may be starting or stopping, "+
			"or a backup or restore may be running\ndata folder: "+dir+"\n", "")
	c.want([]string{"server", "status", "--data-dir", dir, "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"state":"not_answering","address":"http://localhost:7744","data_dir":`+string(quoted)+"}}\n", "")
}
