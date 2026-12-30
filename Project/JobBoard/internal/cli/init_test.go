package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

func initTemplates() ([]repoinit.Template, error) {
	common, err := doctorTemplates()
	return append(common,
		repoinit.Template{Product: repoinit.ClaudeProduct, Path: "CLAUDE.md", Kind: repoinit.KindSection, Content: "Use JobBoard.\n"},
		repoinit.Template{Product: repoinit.GenericProduct, Path: "AGENTS.md", Kind: repoinit.KindSection, Content: "Use JobBoard.\n"},
	), err
}

func (c *testCLI) init(args ...string) (int, string, string) {
	a, run := c.app(append([]string{"init"}, args...)...)
	a.templates = initTemplates
	return run()
}

func TestInitWithANewSoloInstance(t *testing.T) {
	c := newSoloCLI(t)
	c.terminal, c.goos, c.branch = true, "windows", "dev"
	c.remotes = []string{"https://github.com/Zoo/Giraffe.JobBoard.git"}
	c.write("CLAUDE.md", "# mine\n")
	var opened []string
	web := &webUser{t: t}
	c.browse = func(link string) error {
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		opened = append(opened, strings.Split(u.Path, "/")[1])
		switch opened[len(opened)-1] {
		case "join":
			port, err := strconv.Atoi(u.Port())
			if err != nil {
				t.Fatal(err)
			}
			web.address = "http://" + u.Host
			web.join(port, u.Query().Get("code"), "alice")
		case "cli-signin":
			var decided any
			web.post("/cli-signins/"+filepath.Base(u.Path)+"/approve", map[string]string{}, &decided)
		default:
			if _, written := c.files()[repoinit.ConfigPath]; written == (len(opened) == 3) {
				t.Errorf("step-up %d: configuration written: %v", len(opened), written)
			}
			approveStepUp(t, c.dir, link)
		}
		return nil
	}
	c.stdin = "\n\n\n\n\ny\n"
	code, stdout, stderr := c.init()
	if code != 0 {
		t.Fatalf("init: %d\n%s\n%s", code, stdout, stderr)
	}
	if len(opened) != 4 || opened[0] != "join" || opened[1] != "cli-signin" || opened[2] != opened[3] {
		t.Errorf("opened %q", opened)
	}
	for _, want := range []string{
		"1  Start an instance on this machine, now and at every sign-in\n",
		"/join?bootstrap=1\n",
		"Board key, 2 to 6 letters [GJB]: ",
		"Board name [Giraffe.JobBoard]: ",
		"Branch that finished work is merged into [dev]: ",
		"Found in this repository: CLAUDE.md\n",
		"Products, separated by a comma [claude]: ",
		"Enrollment credential for board GJB: up to 50 agents can enroll with it for 30d; ",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("no %q in\n%s", want, stderr)
		}
	}
	if strings.Contains(stdout+stderr, "code=") {
		t.Errorf("the bootstrap code was printed:\n%s", stderr)
	}
	for _, want := range []string{
		"This repository is linked to board GJB of ", "\nCreated board GJB\n", "\nSaved an enrollment credential for the agents on this machine\n",
		"✓ all 8 checks passed\n", "\n     git add .gitignore .jobboard/start.sh CLAUDE.md .jobboard/config.json\n", "\nas alice\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("no %q in\n%s", want, stdout)
		}
	}
	if _, enabled := c.logins.items[c.loginName()]; !enabled || len(c.commits) != 0 {
		t.Errorf("login items %v, commits %q", c.logins.items, c.commits)
	}
	before, saved := c.files(), c.known()
	c.stdin, c.browse = "", func(link string) error {
		t.Errorf("opened %s", link)
		return nil
	}
	for _, args := range [][]string{nil, {"--yes", "--commit", "--create-board", "gjb", "--products", "claude"}} {
		code, stdout, stderr = c.init(args...)
		if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "This repository is already linked to board GJB of ") || !strings.Contains(stdout, "; nothing changed\n") {
			t.Errorf("again %q: %d, %q, %q", args, code, stdout, stderr)
		}
	}
	c.unchanged(before)
	if !slices.Equal(c.known(), saved) || len(c.commits) != 0 {
		t.Errorf("known %v, commits %q", c.known(), c.commits)
	}
}

func (c *soloCLI) loginName() string {
	solo, err := findSolo("default")
	if err != nil {
		c.t.Fatal(err)
	}
	return solo.login
}

type initSetup struct {
	*testCLI
	address string
	answers map[string]string
	seen    []string
	bodies  map[string]string
}

func newInitSetup(t *testing.T) *initSetup {
	t.Helper()
	s := &initSetup{testCLI: newTestCLI(t), bodies: map[string]string{}, answers: map[string]string{
		"GET instance":              `{"data":{"instance_uid":"u1","name":"Home"}}`,
		"GET whoami":                `{"data":{"account":"alice","kind":"human","boards":["GJ"]}}`,
		"GET boards":                `{"data":[{"key":"AB","name":"Other"},{"key":"GJ","name":"Giraffe","repository":"Zoo/Giraffe"}]}`,
		"GET boards/GJ":             `{"data":{"key":"GJ","name":"Giraffe","repository":"Zoo/Giraffe"}}`,
		"GET settings":              `{"data":[{"key":"enrollment_lifetime_ms","value":3600000},{"key":"enrollment_max_uses","value":7},{"key":"backup_schedule","value":"daily"}]}`,
		"POST boards/GJ/enrollment": "",
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
		if r.Header.Get(client.HeaderStepUp) != "" {
			request = "confirmed " + request
		}
		s.seen = append(s.seen, request)
		body, _ := io.ReadAll(r.Body)
		s.bodies[request] = string(body)
		answer := s.answers[request]
		if answer == "" {
			answer = refusedWith("not_found")
		}
		if strings.HasPrefix(answer, `{"error"`) {
			w.WriteHeader(http.StatusForbidden)
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	s.address = server.URL
	s.connect(server.URL, "u1", "Home")
	s.store(credstore.HumanKey("u1"), "human")
	s.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	s.answers["POST enroll/check"] = checkedCredential("GJ", "active", "2027-01-20T10:00:00Z")
	s.remotes = []string{"git@github.com:zoo/giraffe.git"}
	s.terminal, s.goos = true, "windows"
	return s
}

func TestInitWithAKnownInstanceAndBoard(t *testing.T) {
	s := newInitSetup(t)
	s.stdin = "9\n\n\ncodex\nother\ny\n"
	code, stdout, stderr := s.init("--commit")
	if code != 0 {
		t.Fatalf("init: %d\n%s\n%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"  1  Home at " + s.address + "\n  2  Start an instance on this machine, now and at every sign-in\n  3  Connect to an instance at another address\nNumber [1]: warning: type a number from 1 to 3\n",
		"  1  AB Other\n  2  GJ Giraffe\n  3  Create a new board\nNumber [2]: ",
		"warning: the agent products must be claude or other, or both separated by a comma, not \"codex\"\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("no %q in\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "Enrollment credential") || strings.Contains(stdout, "as alice") {
		t.Errorf("a credential was created again:\n%s\n%s", stderr, stdout)
	}
	if want := [][]string{{commitMessage, ".gitignore", ".jobboard/start.sh", "AGENTS.md", ".jobboard/config.json"}}; len(s.commits) != 1 || !slices.Equal(s.commits[0], want[0]) {
		t.Errorf("commits = %q", s.commits)
	}
	if !strings.Contains(stdout, "✓ all 8 checks passed\n\nNext steps:\n  1. Look at the new commit") {
		t.Errorf("stdout\n%s", stdout)
	}
}

func TestInitUnattended(t *testing.T) {
	s := newInitSetup(t)
	s.terminal = false
	code, stdout, stderr := s.init("--token", "human", "--instance", "Home", "--board", "gj", "--products", "claude,other", "--yes", "--json")
	var answer struct {
		OK   bool
		Data struct {
			Board, Address, Result string
			Products               []string
			Changes                []repoChange
			Checks                 []checkResult
			CredentialCreated      bool `json:"credential_created"`
		}
	}
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("%v: %d, %q, %q", err, code, stdout, stderr)
	}
	d := answer.Data
	if code != 0 || !answer.OK || d.Board != "GJ" || d.Address != s.address || d.Result != "ok" || len(d.Products) != 2 || len(d.Changes) != 5 || len(d.Checks) != 8 || d.CredentialCreated {
		t.Errorf("init = %d, %s", code, stdout)
	}
	if strings.Contains(stderr, "[") || !strings.Contains(stderr, "create ") {
		t.Errorf("stderr %q; want the preview and no question", stderr)
	}
}

func TestInitLeavesEverythingWhenThePreviewIsDeclined(t *testing.T) {
	s := newInitSetup(t)
	before := s.files()
	s.stdin = "\n\n\nn\n"
	code, _, stderr := s.init()
	if code != 1 || !strings.HasSuffix(stderr, "error: not set up: the preview was not confirmed, and no file was changed\n") {
		t.Errorf("declined: %d, %q", code, stderr)
	}
	s.stdin = "\n"
	if code, _, stderr = s.init(); code != 1 || !strings.HasSuffix(stderr, "error: not set up: there is no answer to the question\n") {
		t.Errorf("no answer: %d, %q", code, stderr)
	}
	s.unchanged(before)
}

func TestInitCreatesAMissingCredentialWithTheShownLimits(t *testing.T) {
	s := newInitSetup(t)
	if err := s.creds.Delete(credstore.Service, credstore.EnrollKey("u1", "GJ")); err != nil {
		t.Fatal(err)
	}
	delete(s.answers, "POST boards/GJ/enrollment")
	s.stdin = "y\n"
	args := []string{"--instance", "Home", "--board", "GJ", "--products", "claude"}
	code, _, stderr := s.init(args...)
	if code == 0 || !strings.Contains(stderr, "up to 7 agents can enroll with it for 1h;") || !strings.Contains(stderr, "error: agents cannot enroll yet, because no enrollment credential is stored; run \"jobboard init\" again to create one: ") {
		t.Fatalf("refused: %d, %q", code, stderr)
	}
	sent := s.seen[len(s.seen)-1]
	if body := s.bodies[sent]; !strings.HasPrefix(sent, "POST boards/GJ/enroll") || body != `{"lifetime_seconds":3600,"max_uses":7}` {
		t.Fatalf("sent %s %s", sent, body)
	}
	before := s.files()
	s.answers[sent] = `{"data":{"id":3,"board":"GJ","status":"active","credential":"jbe_new","max_uses":7},"acted_as":"alice"}`
	s.stdin = "y\n"
	code, stdout, stderr := s.init()
	if code != 0 || !strings.Contains(stderr, "\nCreate this enrollment credential? [y/N] ") || strings.Contains(stdout+stderr, "jbe_new") || !strings.Contains(stdout, "\nas alice\n") {
		t.Errorf("again: %d, %q, %q", code, stdout, stderr)
	}
	if got, _ := s.creds.Get(credstore.Service, credstore.EnrollKey("u1", "GJ")); got != "jbe_new" {
		t.Errorf("stored %q", got)
	}
	s.unchanged(before)
}

func TestInitRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*initSetup)
		args    []string
		code    int
		want    string
		asked   bool
	}{
		{"no terminal", func(s *initSetup) { s.terminal = false }, nil, 13, "run jobboard init in a terminal, or pass --yes", false},
		{"no terminal and no token", func(s *initSetup) { s.terminal = false }, []string{"--yes"}, 8, "a human must run jobboard init", false},
		{"agent signs", func(s *initSetup) { s.env["CLAUDECODE"] = "1" }, nil, 8, "a human must run jobboard init", false},
		{"agent's worktree", func(s *initSetup) { s.record = identity.Record{WorktreeID: "w1"} }, nil, 8, "a human must run jobboard init", false},
		{"agent's token", func(s *initSetup) { s.answers["GET whoami"] = `{"data":{"account":"claude@x","kind":"agent"}}` }, []string{"--token", "agent", "--yes", "--board", "GJ"}, 12, "claude@x is an agent", true},
		{"both boards", nil, []string{"--board", "GJ", "--create-board", "AB"}, 13, "not both", false},
		{"bad key", nil, []string{"--create-board", "G1"}, 13, "2 to 6 letters", false},
		{"empty board", nil, []string{"--board", ""}, 13, "must not be empty", false},
		{"product", nil, []string{"--products", "codex"}, 13, "claude or other", false},
		{"no board with yes", nil, []string{"--yes"}, 13, "--create-board GI", false},
		{"unknown board", nil, []string{"--yes", "--board", "XY"}, 2, "create it with --create-board XY", true},
		{"archived board", func(s *initSetup) { s.answers["GET boards/GJ"] = `{"data":{"key":"GJ","name":"G","archived":true}}` }, []string{"--yes", "--board", "GJ"}, 5, "board GJ is archived", true},
		{"other instance there", func(s *initSetup) { s.answers["GET instance"] = `{"data":{"instance_uid":"u2","name":"Fake"}}` }, []string{"--yes", "--board", "GJ"}, 8, "its ID is u2, but you confirmed u1", true},
		{"several instances", func(s *initSetup) { s.connect("http://localhost:1", "u2", "Work") }, []string{"--yes", "--board", "GJ"}, 13, "choose one with --instance", false},
		{"existing board", func(s *initSetup) { s.answers["POST boards"] = refusedWith("conflict") }, []string{"--yes", "--create-board", "GJ"}, 5, "board GJ was not created: it exists already; link the repository to it with --board GJ", true},
		{"ignored file", func(s *initSetup) { s.ignored = []string{"CLAUDE.md"} }, []string{"--yes", "--board", "GJ", "--commit"}, 5, "--commit cannot commit CLAUDE.md, because git ignores it", true},
		{"own changes", func(s *initSetup) { s.changed = []string{"CLAUDE.md"} }, []string{"--yes", "--board", "GJ", "--commit"}, 5, "--commit would also commit your own changes to CLAUDE.md", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newInitSetup(t)
			before := s.files()
			if tc.prepare != nil {
				tc.prepare(s)
			}
			code, stdout, stderr := s.init(tc.args...)
			if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.want) || (len(s.seen) > 0) != tc.asked {
				t.Errorf("%d, %q, %q, requests %q", code, stdout, stderr, s.seen)
			}
			if tc.name == "other instance there" && !slices.Equal(s.seen, []string{"GET instance"}) {
				t.Errorf("requests %q", s.seen)
			}
			s.unchanged(before)
		})
	}
}

func TestInitConnectsToAnotherAddressOnceConfirmed(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		s := newInitSetup(t)
		if err := os.Remove(filepath.Join(s.home, client.InstancesFileName)); err != nil {
			t.Fatal(err)
		}
		s.stdin = "2\nhttp://example.com\n" + s.address + "\nn\n"
		if confirmed {
			s.stdin = "2\n" + s.address + "\ny\n\n\ny\n"
		}
		code, _, stderr := s.init()
		if !strings.Contains(stderr, "ID:      u1\nConnect to this instance? [y/N] ") || strings.Contains(stderr, "warning: ") == confirmed {
			t.Errorf("confirmed %v: %q", confirmed, stderr)
		}
		if (code == 0) != confirmed || (len(s.known()) == 1) != confirmed {
			t.Errorf("confirmed %v: exit %d, saved %v, %q", confirmed, code, s.known(), stderr)
		}
	}
}

func TestInitJoinsTheInstanceOfTheRepository(t *testing.T) {
	c, s := newJoinCLI(t)
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	before := c.files()
	c.stdin = "y\n"
	var opened []string
	c.browse = func(link string) error {
		opened = append(opened, link)
		return nil
	}
	_, stdout, stderr := c.run("init")
	if !strings.HasPrefix(stderr, joinQuestion(s.url)) || !strings.HasPrefix(stdout, "This repository is already linked to board GJ of Home at ") {
		t.Errorf("%q, %q", stdout, stderr)
	}
	if len(opened) != 1 || c.humanToken() != storedHuman || len(c.known()) != 1 {
		t.Errorf("opened %q, token %q, saved %v", opened, c.humanToken(), c.known())
	}
	c.unchanged(before)
}

func TestInitReportsWhatDoctorFinds(t *testing.T) {
	s := newInitSetup(t)
	s.helper = errors.New("no processes")
	code, stdout, _ := s.init("--yes", "--board", "GJ", "--json")
	if code != 27 || !strings.Contains(stdout, `"ok":false,"data":{"instance":"Home"`) || !strings.HasSuffix(stdout, `"error":{"code":"setup_problem","message":"1 of 8 checks needs attention","details":{}}}`+"\n") {
		t.Errorf("%d, %s", code, stdout)
	}
	if s.files()[repoinit.ConfigPath] == "" {
		t.Error("the repository was not set up")
	}
}

func TestInitGoesOnAfterNobodyRegistered(t *testing.T) {
	c := newSoloCLI(t)
	c.terminal = true
	var link string
	c.browse = func(opened string) error {
		link = opened
		return nil
	}
	c.stdin = "\n"
	a, run := c.app("init")
	a.signInWait = time.Millisecond
	if code, _, stderr := run(); code != 8 || !strings.HasSuffix(stderr, "error: not set up: nobody registered on the new instance; it keeps running, so run \"jobboard init\" again to go on\n") {
		t.Fatalf("%d, %q", code, stderr)
	}
	first := link
	link = ""
	if a, run = c.app("init"); len(c.known()) != 1 {
		t.Fatalf("saved %v", c.known())
	}
	a.signInWait = time.Millisecond
	if code, _, _ := run(); code != 8 || link != first || !strings.Contains(link, "/join?bootstrap=1&code=") {
		t.Errorf("again: %d, opened %q, want %q", code, link, first)
	}
}

func TestInitWithYesStartsNothingWithoutAUsableBoard(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--yes"}, 13, "error: nothing changed: with --yes, choose the board with --board <KEY>, or create one with --create-board GI\n"},
		{[]string{"--yes", "--board", "GJ"}, 8, "error: identity not resolved: this machine is not connected to an instance that has board GJ; run \"jobboard connect <address>\" first"},
	} {
		c := newSoloCLI(t)
		c.terminal, c.remotes = true, []string{"https://github.com/Zoo/Giraffe.git"}
		c.browse = func(link string) error {
			t.Errorf("%q opened %s", tc.args, link)
			return nil
		}
		before := c.files()
		code, stdout, stderr := c.init(tc.args...)
		if code != tc.code || stdout != "" || !strings.HasPrefix(stderr, tc.want) {
			t.Errorf("%q: %d, %q, %q", tc.args, code, stdout, stderr)
		}
		if _, err := os.Stat(c.dir); !errors.Is(err, os.ErrNotExist) || len(c.logins.calls) != 0 || len(c.spawned) != 0 || len(c.known()) != 0 {
			t.Errorf("%q: data folder %v, login items %q, spawned %q, saved %v", tc.args, err, c.logins.calls, c.spawned, c.known())
		}
		c.unchanged(before)
	}
}

func TestInitReportsAFailedCommit(t *testing.T) {
	s := newInitSetup(t)
	s.noCommit = errors.New("no user name")
	args := []string{"--yes", "--board", "GJ", "--commit"}
	code, stdout, stderr := s.init(args...)
	if code != 1 || !strings.HasSuffix(stderr, "warning: the repository is set up, but its files were not committed: no user name\n") ||
		!strings.Contains(stdout, "✓ all 8 checks passed\n") || !strings.Contains(stdout, "nothing was committed:\n     git add .gitignore ") {
		t.Errorf("%d, %q, %q", code, stdout, stderr)
	}
	s = newInitSetup(t)
	s.noCommit = errors.New("no user name")
	code, stdout, _ = s.init(append(args, "--json")...)
	if code != 1 || !strings.Contains(stdout, `"committed":false,"uncommitted":[".gitignore",`) || !strings.Contains(stdout, `"error":{"code":"unexpected","message":"the repository is set up, but its files were not committed: no user name"`) {
		t.Errorf("--json = %d, %s", code, stdout)
	}
}

func TestInitAgainNamesFilesThatAreNotCommitted(t *testing.T) {
	s := newInitSetup(t)
	if code, _, stderr := s.init("--yes", "--board", "GJ"); code != 0 {
		t.Fatalf("%d, %q", code, stderr)
	}
	s.changed = []string{".jobboard/config.json", "CLAUDE.md"}
	code, stdout, stderr := s.init("--yes", "--commit")
	if code != 0 || !strings.Contains(stdout, "nothing was committed:\n     git add .jobboard/config.json CLAUDE.md\n") || len(s.commits) != 0 {
		t.Errorf("%d, %q, %q, commits %q", code, stdout, stderr, s.commits)
	}
}
