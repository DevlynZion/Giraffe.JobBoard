package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/service"
)

const noSuchPID = 1 << 30

type fakeLoginItems struct {
	items map[string]service.Item
	calls []string
	start func(service.Item)
}

func (f *fakeLoginItems) Enabled(_ context.Context, name string) (bool, error) {
	_, found := f.items[name]
	return found, nil
}

func (f *fakeLoginItems) Enable(_ context.Context, item service.Item, start bool) error {
	f.items[item.Name] = item
	f.calls = append(f.calls, "enable")
	if start {
		f.start(item)
	}
	return nil
}

func (f *fakeLoginItems) Disable(_ context.Context, name string, running bool) error {
	delete(f.items, name)
	call := "disable"
	if running {
		call = "disable running"
	}
	f.calls = append(f.calls, call)
	return nil
}

func (f *fakeLoginItems) Start(_ context.Context, name string) error {
	f.calls = append(f.calls, "start")
	f.start(f.items[name])
	return nil
}

type soloCLI struct {
	*testCLI
	dir     string
	spawned [][]string
}

func newSoloCLI(t *testing.T) *soloCLI {
	c := &soloCLI{testCLI: newTestCLI(t)}
	c.dir = filepath.Join(c.home, "instances", "default")
	c.logins.start = func(item service.Item) { runInProcess(t, item.Args) }
	c.server = func(exe string, args, env []string) (int, error) {
		c.spawned = append(c.spawned, append([]string{exe}, args...))
		for _, entry := range env {
			if strings.HasPrefix(entry, "JOBBOARD_TOKEN=") {
				t.Error("the instance got the caller's token")
			}
		}
		runInProcess(t, args)
		return os.Getpid(), nil
	}
	return c
}

func runInProcess(t *testing.T, args []string) {
	t.Helper()
	if len(args) != 4 || !reflect.DeepEqual(args[:3], []string{"server", "run", "--data-dir"}) {
		t.Errorf("the instance runs with %q", args)
		return
	}
	free := 0
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- instance.Run(ctx, instance.Config{DataDir: args[3], Port: &free, AppVersion: "1.0.0", Stdout: io.Discard, Logger: api.NewLogger(io.Discard, false)})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("instance: %v", err)
		}
	})
}

func (c *soloCLI) solo(command string, wantState string, wantAtSignIn bool) string {
	c.t.Helper()
	code, stdout, stderr := c.run("instance", command, "--json")
	atSignIn := `"start_at_sign_in":false`
	if wantAtSignIn {
		atSignIn = `"start_at_sign_in":true`
	}
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"state":"`+wantState+`"`) || !strings.Contains(stdout, atSignIn) {
		c.t.Errorf("instance %s = %d, %q, %q; want %s, %s", command, code, stdout, stderr, wantState, atSignIn)
	}
	return stdout
}

func TestInstanceStartStatusAndStop(t *testing.T) {
	t.Setenv("JOBBOARD_TOKEN", "secret")
	c := newSoloCLI(t)
	first := c.solo("start", "running", false)
	for _, part := range []string{`"address":"http://localhost:`, `"pid":`, `/join?bootstrap=1"`, `"bootstrap_code_file":`} {
		if !strings.Contains(first, part) {
			t.Errorf("start printed %q, without %s", first, part)
		}
	}
	c.solo("start", "running", false)
	if want := [][]string{{"/opt/jobboard", "server", "run", "--data-dir", c.dir}}; !reflect.DeepEqual(c.spawned, want) {
		t.Errorf("spawned %q, want %q", c.spawned, want)
	}
	code, stdout, stderr := c.run("instance", "status")
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "default: running at http://localhost:") ||
		!strings.Contains(stdout, "\nstarts at sign-in: no\ndata folder: "+c.dir+"\nfirst administrator: open http://localhost:") {
		t.Errorf("status: %d, %q, %q", code, stdout, stderr)
	}
	c.solo("stop", "stopped", false)
	c.want([]string{"instance", "stop"}, 0, "default: not running\nstarts at sign-in: no\ndata folder: "+c.dir+"\n", "")
	c.solo("status", "stopped", false)
}

func TestInstanceEnableAndDisable(t *testing.T) {
	c := newSoloCLI(t)
	c.solo("disable", "stopped", false)
	c.solo("enable", "running", true)
	c.solo("stop", "stopped", true)
	c.solo("start", "running", true)
	c.solo("enable", "running", true)
	c.solo("disable", "running", false)
	c.solo("stop", "stopped", false)
	if want := []string{"enable", "start", "enable", "disable running"}; !reflect.DeepEqual(c.logins.calls, want) || c.spawned != nil {
		t.Errorf("login item calls %q, spawned %q, want %q", c.logins.calls, c.spawned, want)
	}
}

func TestInstanceStartFailures(t *testing.T) {
	c := newSoloCLI(t)
	pid := noSuchPID
	c.server = func(string, []string, []string) (int, error) { return pid, nil }
	if code, _, stderr := c.run("instance", "start"); code != 1 || !strings.Contains(stderr, "stopped while it was starting; to see why, run: jobboard server run --data-dir") {
		t.Errorf("a process that ends: %d, %q", code, stderr)
	}
	pid, c.soloWait = os.Getpid(), 300*time.Millisecond
	if code, _, stderr := c.run("instance", "start"); code != 10 || !strings.Contains(stderr, "did not answer in time") {
		t.Errorf("a process that never answers: %d, %q", code, stderr)
	}
	c.server = func(string, []string, []string) (int, error) { return 0, errors.New("no such program") }
	if code, _, stderr := c.run("instance", "start"); code != 1 || !strings.Contains(stderr, "no such program") {
		t.Errorf("a missing program: %d, %q", code, stderr)
	}
	c.logins.start = func(service.Item) {}
	if code, _, stderr := c.run("instance", "enable"); code != 10 || !strings.Contains(stderr, "is set to start at sign-in, but the instance did not answer in time") {
		t.Errorf("a login item that never answers: %d, %q", code, stderr)
	}
}

func TestInstanceFolderHeldByAnotherCommand(t *testing.T) {
	c := newSoloCLI(t)
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := filelock.TryLock(filepath.Join(c.dir, instance.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unlock() })
	c.soloWait = 200 * time.Millisecond
	c.solo("status", "not_answering", false)
	for _, command := range []string{"stop", "start"} {
		if code, _, _ := c.run("instance", command); code != 10 {
			t.Errorf("%s: exit %d, want 10", command, code)
		}
	}
	if c.spawned != nil {
		t.Errorf("start spawned %q while the folder was in use", c.spawned)
	}
}

func TestInstanceNames(t *testing.T) {
	c := newSoloCLI(t)
	for _, name := range []string{"", "Work", "../x", "a/b", "-a", "a b", "*", strings.Repeat("a", 41)} {
		if code, _, stderr := c.run("instance", "status", "--name="+name); code != 1 || !strings.Contains(stderr, "cannot be the name of an instance") {
			t.Errorf("%q: %d, %q", name, code, stderr)
		}
	}
	for _, command := range []string{"status", "stop"} {
		if code, _, stderr := c.run("instance", command, "--name", "work-2"); code != 1 || !strings.Contains(stderr, `there is no instance "work-2"`) {
			t.Errorf("%s of a missing instance: %d, %q", command, code, stderr)
		}
	}
}

func TestLoginItemNamesTellPortableHomesApart(t *testing.T) {
	t.Setenv(paths.HomeEnv, t.TempDir())
	one, err := findSolo("default")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(paths.HomeEnv, t.TempDir())
	two, err := findSolo("default")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(paths.HomeEnv, "")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	own, err := findSolo("default")
	if err != nil {
		t.Fatal(err)
	}
	if own.login != "default" || one.login == two.login || !strings.HasPrefix(one.login, "default-") {
		t.Errorf("login items %q, %q and %q", own.login, one.login, two.login)
	}
}
