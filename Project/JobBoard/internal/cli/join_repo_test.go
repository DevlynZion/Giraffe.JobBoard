package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

const humanNeeded = "error: identity not resolved: instance \"Home\", which this repository uses, is not connected on this machine; " +
	"a human must run \"jobboard connect <address>\" or \"jobboard init\" in a terminal\n"

func newJoinCLI(t *testing.T) (*testCLI, *signInServer) {
	t.Helper()
	c, s := newSignInCLI(t)
	c.installIntegration(s.url, "u1", "1.0.0")
	c.terminal = true
	return c, s
}

func (c *testCLI) files() map[string]string {
	c.t.Helper()
	files := map[string]string{}
	repo := os.DirFS(c.dir)
	err := fs.WalkDir(repo, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(repo, path)
		files[path] = string(body)
		return err
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return files
}

func (c *testCLI) wantUntouched(before map[string]string) {
	c.t.Helper()
	after := c.files()
	if len(after) != len(before) {
		c.t.Errorf("the repository has %d files, want %d", len(after), len(before))
	}
	for path, body := range before {
		if after[path] != body {
			c.t.Errorf("%s changed", path)
		}
	}
	if c.record != (identity.Record{}) {
		c.t.Errorf("the worktree's git settings hold %+v", c.record)
	}
}

func joinQuestion(address string) string {
	return "This repository uses a JobBoard instance that is not connected on this machine.\n" +
		"Name:    Home\nID:      u1\nAddress: " + address + " (suggested by the repository)\n" +
		"Connect to this address and sign in? [y/N] "
}

func TestAHumanJoinsTheRepositorysInstance(t *testing.T) {
	c, s := newJoinCLI(t)
	before := c.files()
	r := &signInRun{stdin: "y\n"}
	code, stdout, stderr := r.run(c, "whoami")
	if code != 0 || !strings.Contains(stdout, "alice") {
		t.Fatalf("whoami: %d, %q, %q", code, stdout, stderr)
	}
	want := joinQuestion(s.url) + "Connected to Home at " + s.url + " (ID u1)\n" +
		"No account there yet? First open the link of your invitation in your browser.\n" +
		"To sign in to Home, open this link in a browser where you are signed in:\n\n  " + s.link + "\n"
	if !strings.HasPrefix(stderr, want) {
		t.Errorf("stderr %q\nwant %q", stderr, want)
	}
	if known := c.known(); len(known) != 1 || known[0] != (client.Instance{Address: s.url, UID: "u1", Name: "Home"}) {
		t.Errorf("saved %+v", known)
	}
	if c.humanToken() != storedHuman || len(r.opened) != 1 {
		t.Errorf("stored %q, opened %v", c.humanToken(), r.opened)
	}
	s.wantRequests(t, "GET instance", "POST cli-signins", "POST cli-signins/p1/collect", "POST cli-signins/p1/collect", "GET whoami")
	c.wantUntouched(before)
	if code, _, stderr := (&signInRun{}).run(c, "whoami"); code != 0 || stderr != "" {
		t.Errorf("joined already: %d, %q", code, stderr)
	}
}

func TestLoginJoinsAndSignsInOnce(t *testing.T) {
	c, s := newJoinCLI(t)
	code, stdout, stderr := (&signInRun{stdin: "yes\n"}).run(c, "login")
	if code != 0 || stdout != "Signed in as alice\nas alice\n" {
		t.Errorf("login: %d, %q, %q", code, stdout, stderr)
	}
	s.wantRequests(t, "GET instance", "POST cli-signins", "POST cli-signins/p1/collect", "POST cli-signins/p1/collect")
}

func TestPingJoinsToo(t *testing.T) {
	c, s := newJoinCLI(t)
	_, _, stderr := (&signInRun{stdin: "y\n"}).run(c, "ping", "--json")
	if !strings.HasPrefix(stderr, joinQuestion(s.url)) || len(c.known()) != 1 || c.humanToken() != storedHuman {
		t.Errorf("stderr %q, saved %v, token %q", stderr, c.known(), c.humanToken())
	}
}

func TestADeclinedAddressIsNeverCalled(t *testing.T) {
	for _, answer := range []string{"n\n", "\n", "", "yep\n"} {
		c, s := newJoinCLI(t)
		before := c.files()
		code, stdout, stderr := (&signInRun{stdin: answer}).run(c, "whoami")
		if code != 8 || stdout != "" || !strings.HasSuffix(stderr, "is not connected on this machine; the address was not confirmed\n") {
			t.Errorf("%q: %d, %q, %q", answer, code, stdout, stderr)
		}
		s.wantRequests(t)
		if len(c.known()) != 0 {
			t.Errorf("%q: saved %v", answer, c.known())
		}
		c.wantUntouched(before)
	}
}

func TestOnlyAnInteractiveHumanMayJoin(t *testing.T) {
	for name, setUp := range map[string]func(*testCLI) []string{
		"no terminal":      func(c *testCLI) []string { c.terminal = false; return nil },
		"agent name":       func(c *testCLI) []string { c.env[identity.AgentEnv] = "bot"; return nil },
		"agent product":    func(c *testCLI) []string { c.env["CLAUDECODE"] = "1"; return nil },
		"agent's worktree": func(c *testCLI) []string { c.record.WorktreeID = "w1"; return nil },
		"token variable":   func(c *testCLI) []string { c.env[identity.TokenEnv] = "secret"; return nil },
		"token option":     func(*testCLI) []string { return []string{"--token", "secret"} },
	} {
		t.Run(name, func(t *testing.T) {
			for _, command := range []string{"whoami", "ping", "login", "enroll", "next"} {
				c, s := newJoinCLI(t)
				c.stdin = "y\n"
				options := setUp(c)
				record, before := c.record, c.files()
				c.want(append([]string{command}, options...), 8, "", humanNeeded)
				s.wantRequests(t)
				if len(c.known()) != 0 || c.humanToken() != "" || c.record != record {
					t.Errorf("%s: saved %v, token %q, record %+v", command, c.known(), c.humanToken(), c.record)
				}
				c.record = identity.Record{}
				c.wantUntouched(before)
			}
		})
	}
}

func TestDoctorOffersTheRepositorysInstanceOnlyToAHuman(t *testing.T) {
	d := newDoctorSetup(t)
	if err := os.Remove(filepath.Join(d.home, client.InstancesFileName)); err != nil {
		t.Fatal(err)
	}
	d.env["CLAUDECODE"], d.stdin = "1", "y\n"
	if code, _, stderr := d.run("doctor", "--fix"); code != 27 || strings.Contains(stderr, "Connect to") || len(d.seen) != 0 || len(d.known()) != 0 {
		t.Errorf("exit %d, %q, requests %q, saved %v", code, stderr, d.seen, d.known())
	}
}

func TestJoiningRefusesAnotherInstance(t *testing.T) {
	c, s := newJoinCLI(t)
	s.identity = `{"data":{"instance_uid":"u2","name":"Home"}}`
	code, _, stderr := (&signInRun{stdin: "y\n"}).run(c, "whoami")
	if code != 8 || !strings.HasSuffix(stderr, "error: another instance answers at "+s.url+": its ID is u2\n") {
		t.Errorf("%d, %q", code, stderr)
	}
	s.wantRequests(t, "GET instance")
	if len(c.known()) != 0 || c.humanToken() != "" {
		t.Errorf("saved %v, token %q", c.known(), c.humanToken())
	}
}

func TestJoiningNeedsAUsableAddress(t *testing.T) {
	for _, address := range []string{"", "http://example.com", "https://home.example@evil.example", "ftp://localhost"} {
		c := newTestCLI(t)
		c.terminal = true
		c.write(".jobboard/config.json", `{"board":"GJ","instance":"Home","instance_uid":"u1","address":"`+address+`"}`)
		code, _, stderr := (&signInRun{stdin: "y\n"}).run(c, "whoami")
		if code != 8 || strings.Contains(stderr, "[y/N]") || !strings.Contains(stderr, `run "jobboard connect <address>", because the address this repository suggests cannot be used`) {
			t.Errorf("%q: %d, %q", address, code, stderr)
		}
	}
}

func TestJoiningShowsNoControlCharacters(t *testing.T) {
	c := newTestCLI(t)
	c.terminal = true
	c.write(".jobboard/config.json", `{"instance":"Ho\u001b[2J\nAddress: x","instance_uid":"u1\nAddress: x","address":"http://localhost:1"}`)
	_, _, stderr := (&signInRun{stdin: "n\n"}).run(c, "whoami")
	if strings.Contains(stderr, "\x1b") || strings.Contains(stderr, "\nAddress: x") {
		t.Errorf("stderr %q", stderr)
	}
}

func TestAnUnfinishedSignInKeepsTheConfirmedAddress(t *testing.T) {
	c, s := newJoinCLI(t)
	s.collects = []string{`{"data":{"status":"rejected"}}`}
	if code, _, stderr := (&signInRun{stdin: "y\n"}).run(c, "whoami"); code != 12 {
		t.Errorf("%d, %q", code, stderr)
	}
	if len(c.known()) != 1 || c.humanToken() != "" {
		t.Errorf("saved %v, token %q", c.known(), c.humanToken())
	}
	c.want([]string{"whoami"}, 8, "", "error: identity not resolved: no token is given and nobody is signed in to this instance\n")
}

func TestTheRepositorysInstanceIsNotAskedForWhenAnotherIsChosen(t *testing.T) {
	c, s := newJoinCLI(t)
	c.want([]string{"whoami", "--instance", "Work"}, 8, "", "error: identity not resolved: instance \"Work\" is not connected on this machine\n")
	c.want([]string{"whoami", "--board", ""}, 13, "", "error: the board key must not be empty\n")
	c.connect("http://localhost:1", "u1", "Mine")
	c.store(credstore.HumanKey("u1"), "human")
	if _, _, stderr := c.run("ping"); strings.Contains(stderr, "[y/N]") {
		t.Errorf("known by its ID: %q", stderr)
	}
	s.wantRequests(t)
}

func TestTheJoinQuestionLeavesTheNextAnswerInTheInput(t *testing.T) {
	in := strings.NewReader("yes\r\nn\n")
	for _, want := range []string{"yes", "n", ""} {
		if got, err := readLine(in); got != want || err != nil {
			t.Errorf("%q, %v; want %q", got, err, want)
		}
	}
}
