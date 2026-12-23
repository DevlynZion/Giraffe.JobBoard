package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func restore(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{Version: "test"}, &stdout, &stderr)
	root.SetArgs(append([]string{"server", "restore"}, args...))
	err := root.Execute()
	return stdout.String(), err
}

func TestServerRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv(paths.HomeEnv, home)
	dir := filepath.Join(home, "instances", "default")
	newMaintenanceDataDir(t, dir, true)
	st, err := store.Open(context.Background(), dir, store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	b, err := backup.New(st, write.New(st, nil), nil, dir, filepath.Join(dir, "backups")).Take(context.Background(), backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	for _, c := range []struct {
		args  []string
		epoch string
	}{
		{[]string{filepath.Base(b.Path)}, "(epoch 2)"},
		{[]string{b.Path, "--data-dir", empty}, "(epoch 2)"},
	} {
		out, err := restore(c.args...)
		if err != nil || !strings.HasPrefix(out, "Instance restored at ") || !strings.Contains(out, " from "+b.Path+". Changes made after that backup are lost.\n") || !strings.Contains(out, c.epoch) {
			t.Errorf("%v: %q, %v", c.args, out, err)
		}
	}
	if _, err := os.Stat(filepath.Join(empty, store.SecurityFileName)); err != nil {
		t.Errorf("the empty folder got no security store: %v", err)
	}
	if out, err := restore(filepath.Join(dir, "missing")); err == nil || out != "" {
		t.Errorf("a missing backup: %q, %v", out, err)
	}
	if _, err := restore(); err == nil {
		t.Error("no backup given: want an error")
	}
}
