package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/service"
)

const noSuchPID = 1 << 30

type fakeLoginItems struct {
	items map[string]service.Item
	calls []string
	start func(service.Item)

	refuseStart error
}

func (f *fakeLoginItems) Enabled(_ context.Context, name string) (bool, error) {
	_, found := f.items[name]
	return found, nil
}

func (f *fakeLoginItems) Enable(_ context.Context, item service.Item, start bool) error {
	f.calls = append(f.calls, "enable")
	if _, enabled := f.items[item.Name]; start && f.refuseStart != nil && !enabled {
		return f.refuseStart
	}
	f.items[item.Name] = item
	if start && f.refuseStart != nil {
		return f.refuseStart
	}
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
	if f.refuseStart != nil {
		return f.refuseStart
	}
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
	if command == "stop" {
		c.dropRecordedStart()
	}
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

func (c *soloCLI) dropRecordedStart() {
	c.t.Helper()
	process, found, err := instance.ReadProcess(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	if found {
		c.writeProcess(instance.Process{PID: process.PID, Port: process.Port})
	}
}

func (c *soloCLI) writeProcess(process instance.Process) {
	c.t.Helper()
	body, err := json.Marshal(process)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.dir, instance.ProcessFileName), body, 0o600); err != nil {
		c.t.Fatal(err)
	}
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

func (c *soloCLI) useBackup() {
	c.t.Helper()
	source := c.t.TempDir()
	newMaintenanceDataDir(c.t, source, true)
	code, stdout, stderr := c.run("server", "backup", "--data-dir", source, "--json")
	if code != 0 {
		c.t.Fatalf("backup: %d, %q", code, stderr)
	}
	if err := os.CopyFS(c.dir, os.DirFS(takenPath(c.t, stdout))); err != nil {
		c.t.Fatal(err)
	}
}

func filesIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := os.DirFS(dir)
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		body, err := fs.ReadFile(root, path)
		files[path] = info.ModTime().String() + "\n" + string(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestInstanceStartAndEnableRefuseABackup(t *testing.T) {
	c := newSoloCLI(t)
	c.useBackup()
	before := filesIn(t, c.dir)
	refused := func(enabled bool) {
		t.Helper()
		for _, command := range []string{"start", "enable"} {
			code, stdout, stderr := c.run("instance", command)
			if code != 1 || stdout != "" || !strings.Contains(stderr, "is a backup") ||
				!strings.Contains(stderr, `jobboard server restore "`+c.dir+`"`) || strings.Contains(stderr, "to see why") {
				t.Errorf("%s, enabled %v: %d, %q, %q", command, enabled, code, stdout, stderr)
			}
		}
		c.wantStarts(0)
		if !reflect.DeepEqual(filesIn(t, c.dir), before) {
			t.Errorf("enabled %v: the files of the backup changed", enabled)
		}
	}
	refused(false)
	if len(c.logins.items) != 0 {
		t.Errorf("login items %v, want none", c.logins.items)
	}
	c.logins.items = enabledItems(t, c)
	refused(true)
	if want := enabledItems(t, c); !reflect.DeepEqual(c.logins.items, want) {
		t.Errorf("login items %v, want %v", c.logins.items, want)
	}
}

func TestInstanceStartAndEnableCreateAMissingFolder(t *testing.T) {
	for command, enabled := range map[string]bool{"start": false, "enable": true} {
		t.Run(command, func(t *testing.T) {
			c := newSoloCLI(t)
			if _, err := os.Stat(c.dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the folder before %s: %v", command, err)
			}
			c.solo(command, "running", enabled)
		})
	}
}

func (c *soloCLI) usePort(port int) {
	c.t.Helper()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := instance.WriteFile(c.dir, instance.File{Listen: instance.Listen{Host: instance.DefaultHost, Port: port}}); err != nil {
		c.t.Fatal(err)
	}
}

func listenOnLoopback(t *testing.T) (net.Listener, int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, l.Addr().(*net.TCPAddr).Port
}

func (c *soloCLI) useFreePort() {
	c.t.Helper()
	l, port := listenOnLoopback(c.t)
	if err := l.Close(); err != nil {
		c.t.Fatal(err)
	}
	c.usePort(port)
}

func (c *soloCLI) holdFolder() (release func()) {
	c.t.Helper()
	unlock, err := filelock.TryLock(filepath.Join(c.dir, instance.LockFileName))
	if err != nil {
		c.t.Error(err)
		return func() {}
	}
	return sync.OnceFunc(func() { _ = unlock() })
}

func TestInstanceStopWaitsForTheProcess(t *testing.T) {
	c := newSoloCLI(t)
	c.solo("start", "running", false)
	c.dropRecordedStart()
	c.started = proc.StartTime
	c.wantStopToWaitForTheProcess()
}

func TestInstanceStopWaitsForTheProcessWithTheRecordedStartTime(t *testing.T) {
	c := newSoloCLI(t)
	c.solo("start", "running", false)
	c.started = func(int) (time.Time, error) {
		t.Error("stop asked for a start time that instance.pid records")
		return time.Time{}, errors.New("not expected")
	}
	c.wantStopToWaitForTheProcess()
}

func (c *soloCLI) wantStopToWaitForTheProcess() {
	c.t.Helper()
	c.soloWait = 3 * time.Second
	code, _, stderr := c.run("instance", "stop")
	if want := fmt.Sprintf("the instance (process %d) did not stop in time", os.Getpid()); code != 10 || !strings.Contains(stderr, want) {
		c.t.Errorf("stop while the process still runs: %d, %q, want 10, %q", code, stderr, want)
	}
	if used, err := instance.InUse(c.dir); err != nil || used {
		c.t.Errorf("the data folder is in use: %v, %v; only the process should have kept stop waiting", used, err)
	}
}

func TestInstanceStopIgnoresANewerProcessWithTheSameID(t *testing.T) {
	c := newSoloCLI(t)
	c.solo("start", "running", false)
	asked := 0
	c.started = func(pid int) (time.Time, error) {
		asked++
		if _, err := os.Stat(filepath.Join(c.dir, instance.StopFileName)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the start time was read after the stop was requested: %v", err)
		}
		started, err := proc.StartTime(pid)
		return started.Add(-time.Hour), err
	}
	c.solo("stop", "stopped", false)
	if asked != 1 {
		t.Errorf("the start time was read %d times, want once", asked)
	}
}

func TestInstanceStopIgnoresAProgramThatReusedTheIDOfACrashedInstance(t *testing.T) {
	c := newSoloCLI(t)
	started, err := proc.StartTime(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release := c.holdFolder()
	t.Cleanup(release)
	c.writeProcess(instance.Process{PID: os.Getpid(), Port: 7744, StartedAt: started.Add(-time.Hour)})
	c.started, c.soloWait = proc.StartTime, 5*time.Second
	requested := make(chan bool, 1)
	go func() {
		defer release()
		for deadline := time.Now().Add(c.soloWait); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(c.dir, instance.StopFileName)); err == nil {
				requested <- true
				return
			}
		}
		requested <- false
	}()
	code, stdout, stderr := c.run("instance", "stop", "--json")
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"state":"stopped"`) {
		t.Errorf("stop = %d, %q, %q; want it to end once the folder is free", code, stdout, stderr)
	}
	if !<-requested {
		t.Error("stop did not write the stop request")
	}
}

func TestInstanceStartTriesTheLoginItemOnceMore(t *testing.T) {
	c := newSoloCLI(t)
	c.solo("enable", "running", true)
	c.solo("stop", "stopped", true)
	c.logins.calls, c.retry = nil, 300*time.Millisecond
	run, starts := c.logins.start, 0
	c.logins.start = func(item service.Item) {
		if starts++; starts == 2 {
			run(item)
		}
	}
	c.solo("start", "running", true)
	if want := []string{"start", "start"}; !reflect.DeepEqual(c.logins.calls, want) {
		t.Errorf("an ignored start: login item calls %q, want %q", c.logins.calls, want)
	}
	c.solo("stop", "stopped", true)

	c.logins.calls, c.soloWait = nil, 1500*time.Millisecond
	c.logins.start = func(service.Item) {}
	c.useFreePort()
	if code, _, stderr := c.run("instance", "start"); code != 10 || !strings.Contains(stderr, "did not answer in time; to see why, run: jobboard server run --data-dir") {
		t.Errorf("a login item that is always ignored: %d, %q", code, stderr)
	}
	if want := []string{"start", "start"}; !reflect.DeepEqual(c.logins.calls, want) {
		t.Errorf("a login item that is always ignored: calls %q, want %q", c.logins.calls, want)
	}

	c.logins.calls = nil
	release := func() {}
	c.logins.start = func(service.Item) { release = c.holdFolder() }
	code, _, stderr := c.run("instance", "start")
	release()
	if code != 10 || !strings.Contains(stderr, "did not answer in time") {
		t.Errorf("a slow start: %d, %q", code, stderr)
	}
	if want := []string{"start"}; !reflect.DeepEqual(c.logins.calls, want) {
		t.Errorf("a slow start: login item calls %q, want %q", c.logins.calls, want)
	}
}

func TestInstanceEnableWithARefusedStart(t *testing.T) {
	c := newSoloCLI(t)
	c.useFreePort()
	c.logins.refuseStart = errors.New("the system refused")
	const still = "; the instance is still set to start at sign-in"
	if code, _, stderr := c.run("instance", "enable"); code != 1 || !strings.Contains(stderr, "the system refused") || strings.Contains(stderr, "still set") {
		t.Errorf("a new login item: %d, %q", code, stderr)
	}
	c.logins.refuseStart = nil
	c.solo("enable", "running", true)
	c.solo("stop", "stopped", true)
	c.logins.refuseStart = errors.New("the system refused")
	if code, _, stderr := c.run("instance", "enable"); code != 1 || !strings.Contains(stderr, "the system refused"+still) {
		t.Errorf("an enabled instance: %d, %q", code, stderr)
	}
	c.solo("status", "stopped", true)
}

func TestInstanceStartNamesATakenPort(t *testing.T) {
	c := newSoloCLI(t)
	_, port := listenOnLoopback(t)
	c.usePort(port)
	c.soloWait = 300 * time.Millisecond
	want := fmt.Sprintf("another program listens on port %d, which this instance is set to use: run jobboard server run --data-dir \"%s\" --port 0 once, "+
		"which picks a free port and keeps it for later starts, stop it with Ctrl+C, then start the instance again", port, c.dir)
	check := func(name string, wantCode int, args ...string) {
		t.Helper()
		if code, _, stderr := c.run(args...); code != wantCode || !strings.Contains(stderr, want) || strings.Contains(stderr, "to see why") {
			t.Errorf("%s: %d, %q, want %d, %q", name, code, stderr, wantCode, want)
		}
	}
	c.server = func(string, []string, []string) (int, error) { return noSuchPID, nil }
	check("a process that ends", 1, "instance", "start")
	c.logins.start = func(service.Item) {}
	check("enable", 10, "instance", "enable")
	check("a login item", 10, "instance", "start")
	c.logins.refuseStart = errors.New("the system refused")
	check("a refused start", 1, "instance", "start")
}

func TestInstanceStartFailures(t *testing.T) {
	c := newSoloCLI(t)
	c.useFreePort()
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
	for _, command := range []string{"stop", "start", "enable"} {
		if code, _, _ := c.run("instance", command); code != 10 {
			t.Errorf("%s: exit %d, want 10", command, code)
		}
	}
	c.wantStarts(0, "enable")
}

func (c *soloCLI) holdFolderFor(d time.Duration) {
	c.t.Helper()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		c.t.Fatal(err)
	}
	var freed atomic.Bool
	unlock := c.holdFolder()
	release := func() {
		freed.Store(true)
		unlock()
	}
	timer := time.AfterFunc(d, release)
	c.t.Cleanup(func() {
		timer.Stop()
		release()
	})
	mustBeFree := func() {
		if !freed.Load() {
			c.t.Error("the instance was started while the folder was held")
		}
	}
	spawn, start := c.server, c.logins.start
	c.server = func(exe string, args, env []string) (int, error) {
		mustBeFree()
		return spawn(exe, args, env)
	}
	c.logins.start = func(item service.Item) {
		mustBeFree()
		start(item)
	}
}

func (c *soloCLI) ignoreFirstLoginStart() {
	run, starts := c.logins.start, 0
	c.logins.start = func(item service.Item) {
		if starts++; starts > 1 {
			run(item)
		}
	}
}

func (c *soloCLI) wantStarts(spawned int, logins ...string) {
	c.t.Helper()
	if len(c.spawned) != spawned || !reflect.DeepEqual(c.logins.calls, logins) {
		c.t.Errorf("spawned %q, login item calls %q; want %d spawned and calls %q", c.spawned, c.logins.calls, spawned, logins)
	}
}

const shortHold = 500 * time.Millisecond

func TestInstanceStartAfterAnotherCommandHeldTheFolder(t *testing.T) {
	c := newSoloCLI(t)
	c.holdFolderFor(shortHold)
	c.solo("start", "running", false)
	c.wantStarts(1)
}

func TestInstanceStartOfALoginItemAfterAnotherCommandHeldTheFolder(t *testing.T) {
	for name, ignored := range map[string]bool{"started": false, "ignored once": true} {
		t.Run(name, func(t *testing.T) {
			c := newSoloCLI(t)
			c.logins.items = enabledItems(t, c)
			want := []string{"start"}
			if ignored {
				c.retry = 300 * time.Millisecond
				c.ignoreFirstLoginStart()
				want = append(want, "start")
			}
			c.holdFolderFor(shortHold)
			c.solo("start", "running", true)
			c.wantStarts(0, want...)
		})
	}
}

func enabledItems(t *testing.T, c *soloCLI) map[string]service.Item {
	t.Helper()
	solo, err := findSolo("default")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]service.Item{solo.login: {Name: solo.login, Program: c.exe, Args: []string{"server", "run", "--data-dir", c.dir}}}
}

func TestInstanceEnableAfterAnotherCommandHeldTheFolder(t *testing.T) {
	for name, ignored := range map[string]bool{"started": false, "ignored once": true} {
		t.Run(name, func(t *testing.T) {
			c := newSoloCLI(t)
			want := []string{"enable", "start"}
			if ignored {
				c.retry = 300 * time.Millisecond
				c.ignoreFirstLoginStart()
				want = append(want, "start")
			}
			c.holdFolderFor(shortHold)
			c.solo("enable", "running", true)
			c.wantStarts(0, want...)
		})
	}
}

func TestInstanceEnableWithARefusedStartAfterAnotherCommandHeldTheFolder(t *testing.T) {
	c := newSoloCLI(t)
	c.useFreePort()
	c.logins.refuseStart = errors.New("the system refused")
	c.holdFolderFor(shortHold)
	if code, _, stderr := c.run("instance", "enable"); code != 1 || !strings.Contains(stderr, "is set to start at sign-in, but the system refused") {
		t.Errorf("enable: %d, %q", code, stderr)
	}
	c.solo("status", "stopped", true)
}

func TestInstanceIsNotStartedTwiceWhenTheHolderAnswers(t *testing.T) {
	for command, calls := range map[string][]string{"start": nil, "enable": {"enable"}} {
		t.Run(command, func(t *testing.T) {
			c := newSoloCLI(t)
			c.solo("start", "running", false)
			serving, found, err := instance.ReadProcess(c.dir)
			if err != nil || !found {
				t.Fatalf("the serving instance: %v, %v", found, err)
			}
			c.dir = filepath.Join(c.home, "instances", "slow")
			c.spawned = nil
			c.holdFolderFor(time.Hour)
			answer := time.AfterFunc(shortHold, func() { c.writeProcess(serving) })
			t.Cleanup(func() { answer.Stop() })
			code, stdout, stderr := c.run("instance", command, "--name", "slow", "--json")
			if code != 0 || !strings.Contains(stdout, `"state":"running"`) {
				t.Errorf("%s = %d, %q, %q", command, code, stdout, stderr)
			}
			c.wantStarts(0, calls...)
		})
	}
}

func TestInstanceStartWaitsNoLongerAfterAnotherCommandHeldTheFolder(t *testing.T) {
	c := newSoloCLI(t)
	c.useFreePort()
	spawned := 0
	c.server = func(string, []string, []string) (int, error) {
		spawned++
		return os.Getpid(), nil
	}
	c.soloWait = 5 * time.Second
	c.holdFolderFor(3 * time.Second)
	began := time.Now()
	code, _, stderr := c.run("instance", "start")
	if code != 10 || !strings.Contains(stderr, "did not answer in time") || spawned != 1 {
		t.Errorf("start = %d, %q after %d starts, want 10 after 1", code, stderr, spawned)
	}
	if took := time.Since(began); took >= 8*time.Second {
		t.Errorf("start took %s, want about %s with the wait for the folder", took, c.soloWait)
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
