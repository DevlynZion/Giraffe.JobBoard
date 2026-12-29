package update

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const actEnv = "JOBBOARD_UPDATE_TEST_ACT"

func TestMain(m *testing.M) {
	act := os.Getenv(actEnv)
	if act == "" {
		os.Exit(m.Run())
	}
	program, err := os.Executable()
	left := ""
	if err == nil && act == "replace" {
		err = Replace(program, []byte("new"))
	} else if err == nil {
		left, err = Remove(program)
	}
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Print(left)
	os.Exit(0)
}

func runningCopy(t *testing.T, act string) (program, output string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(t.TempDir(), "jobboard.exe")
	if err := os.WriteFile(program, body, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program)
	temp := t.TempDir()
	cmd.Env = append(os.Environ(), actEnv+"="+act, "TMP="+temp, "TEMP="+temp, "TMPDIR="+temp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return program, string(out)
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	return found
}

func TestARunningProgramReplacesItself(t *testing.T) {
	program, _ := runningCopy(t, "replace")
	if body, err := os.ReadFile(program); err != nil || string(body) != "new" {
		t.Errorf("the program holds %d bytes, %v", len(body), err)
	}
	if info, err := os.Stat(program); err != nil || runtime.GOOS != windows && info.Mode().Perm() != 0o755 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	CleanUp(program)
	if left := names(t, filepath.Dir(program)); len(left) != 1 {
		t.Errorf("files left: %q", left)
	}
}

func TestARunningProgramRemovesItself(t *testing.T) {
	program, left := runningCopy(t, "remove")
	if files := names(t, filepath.Dir(program)); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
	if runtime.GOOS != windows {
		if left != "" {
			t.Errorf("moved to %q", left)
		}
		return
	}
	if !strings.HasPrefix(filepath.Base(left), "jobboard.exe"+asideMark) {
		t.Errorf("moved to %q", left)
	}
	if err := os.Remove(left); err != nil {
		t.Error(err)
	}
}

func TestAFailedSwapKeepsTheProgram(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "jobboard")
	if err := os.WriteFile(program, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := swapAside(filepath.Join(dir, "missing"), program); err == nil {
		t.Error("the swap succeeded")
	}
	if body, err := os.ReadFile(program); err != nil || string(body) != "old" {
		t.Errorf("the program holds %q, %v", body, err)
	}
	if files := names(t, dir); len(files) != 1 {
		t.Errorf("files left: %q", files)
	}
}

func TestSwapAsideAndCleanUp(t *testing.T) {
	dir := t.TempDir()
	program, next := filepath.Join(dir, "jobboard"), filepath.Join(dir, "next")
	for path, body := range map[string]string{program: "old", next: "new", program + asideMark + "X": "older", program + ".txt": "mine"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := swapAside(next, program); err != nil {
		t.Fatal(err)
	}
	CleanUp(program)
	if body, err := os.ReadFile(program); err != nil || string(body) != "new" {
		t.Errorf("the program holds %q, %v", body, err)
	}
	if files := names(t, dir); len(files) != 2 {
		t.Errorf("files left: %q", files)
	}
}

func TestReplaceAndRemoveNeedAProgram(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "jobboard")
	if err := Replace(missing, []byte("new")); err == nil {
		t.Error("replaced a missing program")
	}
	if _, err := Remove(missing); err == nil {
		t.Error("removed a missing program")
	}
	if files := names(t, filepath.Dir(missing)); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
}
