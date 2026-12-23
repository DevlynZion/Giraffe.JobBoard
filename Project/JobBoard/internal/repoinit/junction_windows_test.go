package repoinit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestJunctionsAreNotFollowed(t *testing.T) {
	base := t.TempDir()
	r := testRepo{T: t, dir: filepath.Join(base, "repo")}
	r.write(".git/HEAD", "")
	outside := testRepo{T: t, dir: filepath.Join(base, "outside")}
	outside.write("mine.md", "mine\n")
	plan := r.planInstall(testTemplates(), testConfig("claude"))

	command := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", ".claude", `..\outside`)
	command.Dir = r.dir
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	defer func() { _ = os.Remove(r.path(".claude")) }()
	if err := plan.Apply(); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a junction made after the plan: %v, want ErrUnsafePath", err)
	}
	if _, err := PlanInstall(r.dir, testTemplates(), testConfig("claude")); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a junction before the plan: %v, want ErrUnsafePath", err)
	}
	if got := outside.files(); len(got) != 1 || got["mine.md"] != "mine\n" {
		t.Errorf("outside = %v", got)
	}
}
