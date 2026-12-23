package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func maintenance(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{Version: "test"}, &stdout, &stderr)
	root.SetArgs(append([]string{"server", "maintenance"}, args...))
	err := root.Execute()
	return stdout.String(), err
}

func newMaintenanceDataDir(t *testing.T, dir string, started bool) {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if started {
		if _, err := instance.New(st).Init(context.Background(), instance.ProfileSolo, "Home"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestServerMaintenanceOnAndOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv(paths.HomeEnv, home)
	dir := filepath.Join(home, "instances", "default")
	newMaintenanceDataDir(t, dir, true)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"off"}, "Maintenance mode is already off: changes are accepted and timers continue after a grace period.\n"},
		{[]string{"on"}, "Maintenance mode is on: changes are refused and timers are paused.\n"},
		{[]string{"on", "--data-dir", dir}, "Maintenance mode is already on: changes are refused and timers are paused.\n"},
		{[]string{"off", "--data-dir", dir}, "Maintenance mode is off: changes are accepted and timers continue after a grace period.\n"},
	} {
		if out, err := maintenance(c.args...); err != nil || out != c.want {
			t.Errorf("%v: %q, %v, want %q", c.args, out, err, c.want)
		}
	}
}

func TestServerMaintenanceRefusals(t *testing.T) {
	dir := t.TempDir()
	newMaintenanceDataDir(t, dir, false)
	if out, err := maintenance("on", "--data-dir", dir); contract.CodeOf(err) != contract.NotFound || out != "" {
		t.Errorf("never started: %q, %v", out, err)
	}
	if _, err := maintenance("on", "--data-dir", filepath.Join(dir, "missing")); err == nil {
		t.Error("missing folder: want an error")
	}
	if _, err := maintenance("on", "now", "--data-dir", dir); err == nil {
		t.Error("extra argument: want an error")
	}
}
