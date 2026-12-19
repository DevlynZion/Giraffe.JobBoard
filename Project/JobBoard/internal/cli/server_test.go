package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

func captureRun(t *testing.T) *instance.Config {
	t.Helper()
	var got instance.Config
	saved := runInstance
	runInstance = func(ctx context.Context, cfg instance.Config) error {
		if ctx == nil {
			t.Error("nil context")
		}
		got = cfg
		return nil
	}
	t.Cleanup(func() { runInstance = saved })
	return &got
}

func executeServer(t *testing.T, args ...string) error {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{Version: "1.2.3"}, &stdout, &stderr)
	root.SetArgs(append([]string{"server", "run"}, args...))
	return root.Execute()
}

func TestServerRunDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv(paths.HomeEnv, home)
	got := captureRun(t)

	if err := executeServer(t); err != nil {
		t.Fatalf("server run: %v", err)
	}
	if want := filepath.Join(home, "instances", "default"); got.DataDir != want {
		t.Errorf("DataDir = %q, want %q", got.DataDir, want)
	}
	if got.Port != nil {
		t.Errorf("Port = %d, want nil (from instance.json, else 7744)", *got.Port)
	}
	if got.Profile != "solo" || got.AppVersion != "1.2.3" || got.Stdout == nil || got.Logger == nil {
		t.Errorf("config = %+v", got)
	}
}

func TestServerRunFlags(t *testing.T) {
	got := captureRun(t)
	dir := t.TempDir()

	if err := executeServer(t, "--data-dir", dir, "--port", "0", "--profile", "solo"); err != nil {
		t.Fatalf("server run: %v", err)
	}
	if got.DataDir != dir {
		t.Errorf("DataDir = %q, want %q", got.DataDir, dir)
	}
	if got.Port == nil || *got.Port != 0 {
		t.Errorf("Port = %v, want 0", got.Port)
	}
}

func TestServerRunRefusesTeamProfile(t *testing.T) {
	err := executeServer(t, "--data-dir", filepath.Join(t.TempDir(), "inst"), "--profile", "team")
	if !errors.Is(err, instance.ErrTeamOnHold) {
		t.Errorf("err = %v, want ErrTeamOnHold", err)
	}
}

func TestServerRunRejectsArguments(t *testing.T) {
	captureRun(t)
	if err := executeServer(t, "extra"); err == nil {
		t.Error("server run extra = nil, want an error")
	}
}
