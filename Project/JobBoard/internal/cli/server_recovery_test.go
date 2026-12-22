package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newRecoveryDataDir(t *testing.T, dir string) {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('zion', 'zion', 'human', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func recoveryCode(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{Version: "test"}, &stdout, &stderr)
	root.SetArgs(append([]string{"server", "recovery-code"}, args...))
	err := root.Execute()
	return stdout.String(), err
}

var recoveryOutput = regexp.MustCompile(`^Recovery code for zion \(shown once, works once, until \S+\): ([A-Z2-7]{26})\nRegister a new passkey: open http://localhost:7744/recover\?code=([A-Z2-7]{26})\n$`)

func TestServerRecoveryCodePrintsACode(t *testing.T) {
	home := t.TempDir()
	t.Setenv(paths.HomeEnv, home)
	dir := filepath.Join(home, "instances", "default")
	newRecoveryDataDir(t, dir)
	for name, args := range map[string][]string{"--data-dir": {"zion", "--data-dir", dir}, "default folder": {"zion"}} {
		out, err := recoveryCode(args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if m := recoveryOutput.FindStringSubmatch(out); m == nil || m[1] != m[2] {
			t.Errorf("%s: output = %q", name, out)
		}
	}
}

func TestServerRecoveryCodeRefusals(t *testing.T) {
	dir := t.TempDir()
	newRecoveryDataDir(t, dir)
	if out, err := recoveryCode("nobody", "--data-dir", dir); contract.CodeOf(err) != contract.NotFound || out != "" {
		t.Errorf("unknown account: %q, %v", out, err)
	}
	if _, err := recoveryCode("--data-dir", dir); err == nil {
		t.Error("no account: want an error")
	}
}
