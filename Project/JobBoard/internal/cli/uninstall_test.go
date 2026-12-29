package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/service"
)

const deletedNotRevoked = "warning: the stored credentials were deleted here but not revoked; they stay valid on their instances until they are revoked or expire\n"

func newUninstallCLI(t *testing.T) *testCLI {
	t.Helper()
	c, _ := newUpgradeCLI(t)
	c.connect("http://localhost:1", "u1", "Home")
	c.store(credstore.HumanKey("u1"), "human")
	c.store(credstore.EnrollKey("u1", "GJ"), "enroll")
	c.put("sessions/s1.pid", "1")
	c.put("version-notice", "x")
	c.put("mine.txt", "x")
	c.put("instances/default/jobboard.db", "tickets")
	c.put("instances/default/backups/one/jobboard.db", "tickets")
	c.put("instances/photos/cat.txt", "cat")
	c.write("repository.txt", "x")
	return c
}

func (c *testCLI) put(name, body string) {
	c.t.Helper()
	path := filepath.Join(c.home, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testCLI) has(name string) bool {
	_, err := os.Lstat(filepath.Join(c.home, filepath.FromSlash(name)))
	return err == nil
}

func (c *testCLI) keys() []string {
	c.t.Helper()
	keys, err := c.creds.Keys(credstore.Service)
	if err != nil {
		c.t.Fatal(err)
	}
	return keys
}

func (c *testCLI) wantInstalled(program, config, data bool) {
	c.t.Helper()
	if _, err := os.Lstat(c.exe); (err == nil) != program {
		c.t.Errorf("program there = %v, want %v", err == nil, program)
	}
	for _, name := range []string{"instances.json", "version-notice", "sessions/s1.pid"} {
		if c.has(name) != config {
			c.t.Errorf("%s there = %v, want %v", name, !config, config)
		}
	}
	if (len(c.keys()) > 0) != config {
		c.t.Errorf("credentials %q", c.keys())
	}
	if c.has("instances/default/jobboard.db") != data || c.has("instances/default/backups/one/jobboard.db") != data {
		c.t.Errorf("instance data there = %v, want %v", !data, data)
	}
	if !c.has("mine.txt") || !c.has("instances/photos/cat.txt") {
		c.t.Error("a file that is not JobBoard's was removed")
	}
	if _, err := os.Stat(filepath.Join(c.dir, "repository.txt")); err != nil {
		c.t.Error("the repository was changed")
	}
}

func TestUninstallKeepsInstanceDataByDefault(t *testing.T) {
	c := newUninstallCLI(t)
	c.logins.items[c.login("default")] = service.Item{}
	c.want([]string{"uninstall", "--yes"}, 0, "Removed jobboard from "+c.exe+
		"\nRemoved your settings in "+c.home+" and your stored credentials (2)"+
		"\nKept the data of your instances: "+filepath.Join(c.home, "instances", "default")+"\n", deletedNotRevoked)
	c.wantInstalled(false, false, true)
	if len(c.logins.items) != 0 {
		t.Error("the login item is still there")
	}
}

func (c *testCLI) login(name string) string {
	c.t.Helper()
	solo, err := findSolo(name)
	if err != nil {
		c.t.Fatal(err)
	}
	return solo.login
}

func TestUninstallAsksBeforeItRemovesSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		terminal bool
		answer   string
		removed  bool
	}{
		"yes":         {true, "y\n", true},
		"no":          {true, "n\n", false},
		"no answer":   {true, "", false},
		"no terminal": {false, "y\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newUninstallCLI(t)
			c.terminal, c.stdin = tc.terminal, tc.answer
			code, stdout, stderr := c.run("uninstall")
			if code != 0 || strings.Contains(stdout, "Kept your settings") == tc.removed || strings.Contains(stderr, "Also remove your settings") != tc.terminal {
				t.Errorf("%d, %q, %q", code, stdout, stderr)
			}
			c.wantInstalled(false, !tc.removed, true)
		})
	}
}

func TestUninstallPurgesInstancesOnlyWhenAskedAndConfirmed(t *testing.T) {
	for name, tc := range map[string]struct {
		args     []string
		terminal bool
		answers  string
		code     int
		config   bool
	}{
		"--yes":          {[]string{"--yes"}, false, "", 0, false},
		"both confirmed": {nil, true, "y\ny\n", 0, false},
		"only the data":  {nil, true, "y\nn\n", 0, true},
		"declined":       {nil, true, "n\ny\n", 1, true},
		"no terminal":    {nil, false, "y\ny\n", 13, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newUninstallCLI(t)
			c.terminal, c.stdin = tc.terminal, tc.answers
			code, stdout, stderr := c.run(append([]string{"uninstall", "--purge-instances"}, tc.args...)...)
			if code != tc.code {
				t.Errorf("%d, %q, %q", code, stdout, stderr)
			}
			c.wantInstalled(code != 0, tc.config, code != 0)
		})
	}
}

func TestUninstallIsRefusedWhileAnInstanceRuns(t *testing.T) {
	c := newUninstallCLI(t)
	release, err := filelock.TryLock(filepath.Join(c.home, "instances", "default", instance.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	for _, args := range [][]string{{"uninstall", "--yes"}, {"uninstall", "--yes", "--purge-instances"}} {
		c.want(args, 5, "", "error: nothing changed: the instance \"default\" is running; stop it first with: jobboard instance stop --name default\n")
	}
	c.wantInstalled(true, true, true)
}

func TestUninstallDoesNotPurgeThroughALink(t *testing.T) {
	c := newUninstallCLI(t)
	c.put("elsewhere/jobboard.db", "tickets")
	linkElsewhere(t, filepath.Join(c.home, "instances"))
	if code, _, stderr := c.run("uninstall", "--yes", "--purge-instances"); code != 5 || !strings.Contains(stderr, "is a link") {
		t.Errorf("%d, %q", code, stderr)
	}
	if !c.has("elsewhere/jobboard.db") || !c.has("instances/linked") {
		t.Error("the linked instance was changed")
	}
	c.wantInstalled(true, true, true)
}

func linkElsewhere(t *testing.T, instances string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join("..", "elsewhere"), filepath.Join(instances, "linked")); err != nil {
			t.Fatal(err)
		}
		return
	}
	command := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", "linked", `..\elsewhere`)
	command.Dir = instances
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

func TestUninstallRemovesTheLinkToTheProgram(t *testing.T) {
	c := newUninstallCLI(t)
	program, link := c.exe, filepath.Join(t.TempDir(), "jobboard")
	if err := os.Symlink(program, link); err != nil {
		t.Skip("links cannot be made here: ", err)
	}
	c.exe = link
	code, stdout, stderr := c.run("uninstall", "--yes")
	if code != 0 || !strings.Contains(stdout, "Removed the links to it: "+link) {
		t.Errorf("%d, %q, %q", code, stdout, stderr)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error("the link is still there")
	}
	c.exe = program
	c.wantInstalled(false, false, true)
}

func TestUninstallKeepsALinkToAnotherProgram(t *testing.T) {
	c := newUninstallCLI(t)
	usual, err := paths.ProgramPath()
	if err != nil {
		t.Fatal(err)
	}
	c.put("other/jobboard", "other")
	if err := os.MkdirAll(filepath.Dir(usual), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(c.home, "other", "jobboard"), usual); err != nil {
		t.Skip("links cannot be made here: ", err)
	}
	if code, stdout, stderr := c.run("uninstall", "--yes"); code != 0 || strings.Contains(stdout, "Removed the links") {
		t.Errorf("%d, %q, %q", code, stdout, stderr)
	}
	if body, err := os.ReadFile(filepath.Clean(usual)); err != nil || string(body) != "other" {
		t.Errorf("the link gives %q, %v", body, err)
	}
	c.wantInstalled(false, false, true)
}

func TestUninstallTakesTheProgramFolderOutOfThePath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only the Windows installer changes the PATH")
	}
	for name, tc := range map[string]struct {
		listed, elsewhere bool
		err               error
		stdout, stderr    string
		left              int
	}{
		"listed":               {listed: true, stdout: "Removed FOLDER from your PATH\n"},
		"not listed":           {},
		"registry not written": {listed: true, err: errors.New("denied"), stderr: "warning: FOLDER is still in your PATH: denied\n", left: 1},
		"program elsewhere":    {listed: true, elsewhere: true, left: 1},
	} {
		t.Run(name, func(t *testing.T) {
			c := newUninstallCLI(t)
			usual, err := paths.ProgramPath()
			if err != nil {
				t.Fatal(err)
			}
			folder := filepath.Dir(usual)
			c.put("bin/jobboard.exe", "old")
			if !tc.elsewhere {
				if c.exe, err = filepath.EvalSymlinks(usual); err != nil {
					t.Fatal(err)
				}
			}
			if tc.listed {
				c.path = []string{folder}
			}
			c.pathErr = tc.err
			code, stdout, stderr := c.run("uninstall")
			wantOut, wantErr := strings.ReplaceAll(tc.stdout, "FOLDER", folder), strings.ReplaceAll(tc.stderr, "FOLDER", folder)
			if code != 0 || !strings.Contains(stdout, wantOut) || strings.Contains(stdout, "PATH") != (wantOut != "") || stderr != wantErr {
				t.Errorf("%d, %q, %q", code, stdout, stderr)
			}
			if len(c.path) != tc.left {
				t.Errorf("the PATH is %q", c.path)
			}
			if _, err := os.Stat(folder); (err == nil) != tc.elsewhere {
				t.Errorf("the program folder: %v", err)
			}
		})
	}
}

type undeletable struct {
	*credstore.Memory
}

func (undeletable) Delete(string, string) error {
	return errors.New("locked")
}

func TestUninstallNamesTheInstancesDeletedBeforeAFailure(t *testing.T) {
	c := newUninstallCLI(t)
	a, run := c.app("uninstall", "--yes", "--purge-instances")
	a.openCreds = func() (credstore.Store, error) { return undeletable{c.creds}, nil }
	purged := filepath.Join(c.home, "instances", "default")
	if code, _, stderr := run(); code != 8 || !strings.HasSuffix(stderr, "locked; these instances are deleted already: "+purged+"\n") {
		t.Errorf("%d, %q", code, stderr)
	}
	if _, err := os.Stat(c.exe); err != nil || c.has("instances/default") {
		t.Errorf("program: %v; instance there = %v", err, c.has("instances/default"))
	}
}

func TestUninstallChangesNothingWithoutTheCredentialStore(t *testing.T) {
	c := newUninstallCLI(t)
	a, run := c.app("uninstall", "--yes")
	a.openCreds = func() (credstore.Store, error) { return nil, errors.New("locked") }
	if code, _, stderr := run(); code != 8 {
		t.Errorf("%d, %q", code, stderr)
	}
	c.wantInstalled(true, true, true)
}

func TestUninstallWithAnOwnHomeKeepsOtherCredentials(t *testing.T) {
	c := newUninstallCLI(t)
	c.store(credstore.HumanKey("u2"), "other")
	c.store(credstore.WorktreeKey("w1"), "agent")
	if code, _, stderr := c.run("uninstall", "--yes"); code != 0 || !strings.Contains(stderr, "another installation may use them") {
		t.Errorf("%d, %q", code, stderr)
	}
	if want := []string{credstore.HumanKey("u2"), credstore.WorktreeKey("w1")}; !slices.Equal(c.keys(), want) {
		t.Errorf("credentials left: %q, want %q", c.keys(), want)
	}
}

func TestUninstallOfTheUsersInstallation(t *testing.T) {
	c := newUninstallCLI(t)
	home := t.TempDir()
	t.Setenv(paths.HomeEnv, "")
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(name, filepath.Join(home, name))
	}
	config, err := paths.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := paths.SoloInstancesDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(config, home) || !strings.HasPrefix(root, home) {
		t.Fatalf("not in the temporary folder: %s, %s", config, root)
	}
	for _, path := range []string{filepath.Join(config, "instances.json"), filepath.Join(root, "default", "jobboard.db")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.store(credstore.WorktreeKey("w1"), "agent")
	if code, _, stderr := c.run("uninstall", "--yes"); code != 0 || stderr != deletedNotRevoked {
		t.Errorf("%d, %q", code, stderr)
	}
	if len(c.keys()) != 0 {
		t.Errorf("credentials left: %q", c.keys())
	}
	if _, err := os.Stat(filepath.Join(config, "instances.json")); err == nil {
		t.Error("the settings are still there")
	}
	if _, err := os.Stat(filepath.Join(root, "default", "jobboard.db")); err != nil {
		t.Error("the instance data is gone")
	}
}
