package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	helperModeEnv = "JOBBOARD_PROC_TEST_HELPER"
	helperFileEnv = "JOBBOARD_PROC_TEST_FILE"
	waitTimeout   = 60 * time.Second
)

var testStarted = time.Now()

func TestMain(m *testing.M) {
	switch os.Getenv(helperModeEnv) {
	case "wait-stdin":
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "print-parent":
		fmt.Print(Parent())
		os.Exit(0)
	case "exit-three":
		os.Exit(3)
	case "sleep":
		time.Sleep(waitTimeout)
		os.Exit(0)
	case "write-file":
		if err := writeHelperFile(os.Getenv(helperFileEnv)); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func writeHelperFile(path string) error {
	content := fmt.Sprintf("pid=%d detached=%t", os.Getpid(), runningDetached())
	partial := path + ".partial"
	if err := os.WriteFile(partial, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(partial, path)
}

func testExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

func helperCommand(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(testExecutable(t), "-test.run=^$")
	cmd.Env = append(os.Environ(), helperModeEnv+"="+mode)
	return cmd
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", waitTimeout, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestStartTimeOfCurrentProcessIsJustBeforeTestStart(t *testing.T) {
	started, err := StartTime(os.Getpid())
	if err != nil {
		t.Fatalf("StartTime(self): %v", err)
	}
	if started.After(testStarted.Add(StartTimeTolerance)) {
		t.Errorf("start time %v is after the test package started at %v", started, testStarted)
	}
	if started.Before(testStarted.Add(-time.Minute)) {
		t.Errorf("start time %v is more than a minute before the test package started at %v", started, testStarted)
	}
}

func TestStartTimeIsStable(t *testing.T) {
	first, err := StartTime(os.Getpid())
	if err != nil {
		t.Fatalf("StartTime: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	second, err := StartTime(os.Getpid())
	if err != nil {
		t.Fatalf("StartTime: %v", err)
	}
	if diff := second.Sub(first); diff > StartTimeTolerance || diff < -StartTimeTolerance {
		t.Errorf("start time moved from %v to %v", first, second)
	}
}

func TestStartTimeRejectsInvalidPids(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if _, err := StartTime(pid); !errors.Is(err, ErrNotRunning) {
			t.Errorf("StartTime(%d) error = %v, want ErrNotRunning", pid, err)
		}
	}
}

func TestAliveForCurrentProcess(t *testing.T) {
	started, err := StartTime(os.Getpid())
	if err != nil {
		t.Fatalf("StartTime: %v", err)
	}
	cases := []struct {
		name   string
		offset time.Duration
		want   bool
	}{
		{"exact", 0, true},
		{"half a second later", 500 * time.Millisecond, true},
		{"half a second earlier", -500 * time.Millisecond, true},
		{"at the tolerance", StartTimeTolerance, true},
		{"two seconds later", 2 * time.Second, false},
		{"two seconds earlier", -2 * time.Second, false},
		{"an hour earlier", -time.Hour, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Alive(os.Getpid(), started.Add(c.offset)); got != c.want {
				t.Errorf("Alive(self, start%+v) = %v, want %v", c.offset, got, c.want)
			}
		})
	}
}

func TestAliveFalseForInvalidPid(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if Alive(pid, time.Now()) {
			t.Errorf("Alive(%d) = true, want false", pid)
		}
	}
}

func TestAliveFalseForDeadChild(t *testing.T) {
	cmd := helperCommand(t, "wait-stdin")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	before := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	pid := cmd.Process.Pid
	started, err := StartTime(pid)
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		t.Fatalf("StartTime(child): %v", err)
	}
	if started.Before(before.Add(-2*StartTimeTolerance)) || started.After(time.Now().Add(2*StartTimeTolerance)) {
		t.Errorf("child start time %v is not near %v", started, before)
	}
	if !Alive(pid, started) {
		t.Errorf("Alive(running child) = false, want true")
	}
	if err := stdin.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait for child: %v", err)
	}
	if Alive(pid, started) {
		t.Errorf("Alive(dead child) = true, want false")
	}
	if _, err := StartTime(pid); !errors.Is(err, ErrNotRunning) {
		t.Errorf("StartTime(dead child) error = %v, want ErrNotRunning", err)
	}
}

func TestParentOfChildIsThisProcess(t *testing.T) {
	out, err := helperCommand(t, "print-parent").Output()
	if err != nil {
		t.Fatalf("run child: %v", err)
	}
	parent, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("child printed %q: %v", out, err)
	}
	if parent != os.Getpid() {
		t.Errorf("child's Parent() = %d, want %d", parent, os.Getpid())
	}
}

func TestParentMatchesGetppid(t *testing.T) {
	if got, want := Parent(), os.Getppid(); got != want {
		t.Errorf("Parent() = %d, want %d", got, want)
	}
}

func TestSpawnDetachedRunsHelperThatWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spawned.txt")
	env := append(os.Environ(), helperModeEnv+"=write-file", helperFileEnv+"="+path)
	pid, err := SpawnDetached(testExecutable(t), []string{"-test.run=^$"}, env)
	if err != nil {
		t.Fatalf("SpawnDetached: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("SpawnDetached pid = %d, want > 0", pid)
	}
	var content []byte
	waitFor(t, "the detached helper to write its file", func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		content = data
		return true
	})
	want := fmt.Sprintf("pid=%d detached=true", pid)
	if string(content) != want {
		t.Errorf("helper wrote %q, want %q", content, want)
	}
	waitFor(t, "the detached helper to exit", func() bool {
		_, err := StartTime(pid)
		return errors.Is(err, ErrNotRunning)
	})
}

func TestSpawnDetachedFailsForMissingProgram(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-program")
	if _, err := SpawnDetached(missing, nil, nil); err == nil {
		t.Errorf("SpawnDetached(missing program) error = nil, want an error")
	}
}

func TestRunDetachedWaitsForTheExitCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.txt")
	run := func(ctx context.Context, env ...string) error {
		return RunDetached(ctx, testExecutable(t), []string{"-test.run=^$"}, append(os.Environ(), env...))
	}
	if err := run(t.Context(), helperModeEnv+"=write-file", helperFileEnv+"="+path); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(path); err != nil || !strings.HasSuffix(string(content), "detached=true") {
		t.Errorf("the program wrote %q, %v", content, err)
	}
	var exit *exec.ExitError
	if err := run(t.Context(), helperModeEnv+"=exit-three"); !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("failing program = %v, want exit code 3", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := run(ctx, helperModeEnv+"=sleep"); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > waitTimeout/2 {
		t.Errorf("hanging program = %v after %v", err, time.Since(started))
	}
	if err := RunDetached(t.Context(), filepath.Join(t.TempDir(), "no-such-program"), nil, nil); err == nil {
		t.Error("a missing program ran")
	}
}
