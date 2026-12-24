package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

type signInServer struct {
	url      string
	identity string
	link     string
	collects []string
	hang     bool
	whoAmI   string
	revoke   string
	label    string
	requests []string
}

func (s *signInServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests = append(s.requests, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/"))
	respond := func(body string) {
		if strings.HasPrefix(body, `{"error"`) {
			w.WriteHeader(http.StatusForbidden)
		}
		_, _ = w.Write([]byte(body))
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/instance":
		respond(s.identity)
	case "POST /api/v1/cli-signins":
		var body struct {
			ClientLabel string `json:"client_label"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.label = body.ClientLabel
		respond(`{"data":{"public_id":"p1","user_code":"BCDF-GHJK","poll_secret":"hush","approve_url":"` + s.link + `","expires_in":600}}`)
	case "POST /api/v1/cli-signins/p1/collect":
		if s.hang {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
			return
		}
		next := s.collects[0]
		s.collects = s.collects[1:]
		respond(next)
	case "GET /api/v1/whoami":
		respond(s.whoAmI)
	case "DELETE /api/v1/tokens/7":
		respond(s.revoke)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *signInServer) wantRequests(t *testing.T, want ...string) {
	t.Helper()
	if got := strings.Join(s.requests, ", "); got != strings.Join(want, ", ") {
		t.Errorf("requests = %s\nwant %s", got, strings.Join(want, ", "))
	}
	s.requests = nil
}

func refusedWith(code string) string {
	return `{"error":{"code":"` + code + `","message":"` + code + `"}}`
}

const (
	pendingSignIn = `{"data":{"status":"pending"}}`
	approvedAlice = `{"data":{"status":"collected","token":"jbt_new","account":"alice"},"acted_as":"alice"}`
	storedHuman   = "jbt_new"
)

func newSignInCLI(t *testing.T) (*testCLI, *signInServer) {
	t.Helper()
	c := newTestCLI(t)
	s := &signInServer{
		identity: `{"data":{"instance_uid":"u1","name":"Home"}}`,
		collects: []string{pendingSignIn, approvedAlice},
		whoAmI:   `{"data":{"account":"alice","kind":"human","boards":[],"token_id":7}}`,
		revoke:   `{"data":{"id":7},"acted_as":"alice"}`,
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.url = server.URL
	s.link = server.URL + "/cli-signin/p1"
	return c, s
}

type signInRun struct {
	stdin    string
	wait     time.Duration
	openFail bool
	opened   []string
}

func (r *signInRun) run(c *testCLI, args ...string) (int, string, string) {
	c.stdin = r.stdin
	a, run := c.app(args...)
	if r.wait != 0 {
		a.signInWait = r.wait
	}
	a.openBrowser = func(link string) error {
		r.opened = append(r.opened, link)
		if r.openFail {
			return errors.New("no browser")
		}
		return nil
	}
	return run()
}

func (c *testCLI) known() []client.Instance {
	c.t.Helper()
	known, err := client.NewInstanceStore(c.home).List()
	if err != nil {
		c.t.Fatal(err)
	}
	return known
}

func (c *testCLI) humanToken() string {
	token, _ := c.creds.Get(credstore.Service, credstore.HumanKey("u1"))
	return token
}

func TestConnectAsksForConfirmation(t *testing.T) {
	for _, tc := range []struct {
		answer    string
		connected bool
	}{{"y\n", true}, {" YES \r\n", true}, {"y", true}, {"n\n", false}, {"\n", false}, {"", false}, {"yep\n", false}} {
		c, s := newSignInCLI(t)
		c.terminal = true
		code, stdout, stderr := (&signInRun{stdin: tc.answer}).run(c, "connect", s.url+"/")
		prompt := "Address: " + s.url + "\nName:    Home\nID:      u1\nConnect to this instance? [y/N] "
		if !strings.HasPrefix(stderr, prompt) {
			t.Errorf("%q: stderr %q, want %q", tc.answer, stderr, prompt)
		}
		if !tc.connected {
			if code != 1 || stdout != "" || !strings.HasSuffix(stderr, "error: not connected: the address was not confirmed\n") || len(c.known()) != 0 {
				t.Errorf("%q: %d, %q, %q, saved %v", tc.answer, code, stdout, stderr, c.known())
			}
			continue
		}
		if code != 0 || stdout != "Connected to Home at "+s.url+" (ID u1)\n" {
			t.Errorf("%q: %d, %q, %q", tc.answer, code, stdout, stderr)
		}
		if known := c.known(); len(known) != 1 || known[0] != (client.Instance{Address: s.url, UID: "u1", Name: "Home"}) {
			t.Errorf("%q: saved %+v", tc.answer, known)
		}
	}
}

func TestConnectWithoutATerminalNeedsYes(t *testing.T) {
	c, s := newSignInCLI(t)
	c.want([]string{"connect", s.url}, 13, "", "error: not connected: confirm the address in a terminal, or pass --yes\n")
	s.wantRequests(t)
	c.want([]string{"connect", s.url, "--yes", "--name", " Work ", "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"instance":"Work","instance_name":"Home","instance_uid":"u1","address":"`+s.url+`"}}`+"\n", "")
	if known := c.known(); len(known) != 1 || known[0].Name != "Work" {
		t.Errorf("saved %+v", known)
	}
}

func TestConnectWithANameStillConfirmsTheInstancesOwn(t *testing.T) {
	c, s := newSignInCLI(t)
	c.terminal = true
	code, stdout, stderr := (&signInRun{stdin: "y\n"}).run(c, "connect", s.url, "--name", "Work")
	if want := "Address: " + s.url + "\nName:    Home\nID:      u1\nSave as: Work\nConnect to this instance? [y/N] "; stderr != want {
		t.Errorf("stderr %q\nwant %q", stderr, want)
	}
	if want := "Connected to Work at " + s.url + " (its own name is Home, ID u1)\n"; code != 0 || stdout != want {
		t.Errorf("%d, %q, want %q", code, stdout, want)
	}
	if known := c.known(); len(known) != 1 || known[0].Name != "Work" {
		t.Errorf("saved %+v", known)
	}
}

func TestConnectWarnsWhenTheIDIsKnownAtAnotherAddress(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect("http://localhost:1", "u1", "Home")
	c.terminal = true
	const warning = "warning: this ID is already known at http://localhost:1; its stored sign-in will also be used here\n"
	code, _, stderr := (&signInRun{stdin: "n\n"}).run(c, "connect", s.url)
	if code != 1 || !strings.HasPrefix(stderr, warning+"Address: ") || len(c.known()) != 1 {
		t.Errorf("%d, %q, saved %v; want the warning before the question", code, stderr, c.known())
	}
	c.want([]string{"connect", s.url, "--yes"}, 0, "Connected to Home at "+s.url+" (ID u1)\n", warning)
}

func TestTheLastConnectedAddressIsUsed(t *testing.T) {
	c, first := newSignInCLI(t)
	moved := &signInServer{identity: first.identity, whoAmI: first.whoAmI}
	server := httptest.NewServer(moved)
	t.Cleanup(server.Close)
	moved.url = server.URL
	used := func(why string, want, other *signInServer) {
		t.Helper()
		first.requests, moved.requests = nil, nil
		if code, _, stderr := c.run("whoami", "--token", "secret"); code != 0 {
			t.Errorf("%s: exit %d, %q", why, code, stderr)
		}
		if len(want.requests) == 0 || len(other.requests) != 0 {
			t.Errorf("%s: %s got %q, %s got %q", why, want.url, want.requests, other.url, other.requests)
		}
	}
	connect := func(s *signInServer) {
		t.Helper()
		c.terminal = !c.terminal
		args := []string{"connect", s.url}
		if !c.terminal {
			args = append(args, "--yes")
		}
		if code, _, stderr := (&signInRun{stdin: "y\n"}).run(c, args...); code != 0 {
			t.Fatalf("%v: exit %d, %q", args, code, stderr)
		}
	}
	connect(first)
	used("one address", first, moved)
	connect(moved)
	used("moved", moved, first)
	connect(first)
	used("switched back", first, moved)
	connect(moved)
	used("switched again", moved, first)
	if known := c.known(); len(known) != 2 {
		t.Errorf("saved %+v, want both addresses", known)
	}
}

func TestAMovedInstanceIsReachedAfterTheOldAddressStops(t *testing.T) {
	c, moved := newSignInCLI(t)
	old := httptest.NewServer(&signInServer{identity: moved.identity, whoAmI: moved.whoAmI})
	t.Cleanup(old.Close)
	for _, address := range []string{old.URL, moved.url} {
		if code, _, stderr := c.run("connect", address, "--yes"); code != 0 {
			t.Fatalf("connect %s: exit %d, %q", address, code, stderr)
		}
		old.Close()
	}
	moved.requests = nil
	if code, _, stderr := c.run("whoami", "--token", "secret"); code != 0 || len(moved.requests) == 0 {
		t.Errorf("exit %d, %q, requests %q", code, stderr, moved.requests)
	}
}

func TestAnExistingFileWithTwoAddressesUsesTheFirst(t *testing.T) {
	c := newTestCLI(t)
	const saved = `{"format":1,"instances":[{"address":"http://localhost:1","instance_uid":"u1","name":"Home"},{"address":"http://localhost:2","instance_uid":"u1","name":"Home"}]}`
	if err := os.WriteFile(filepath.Join(c.home, client.InstancesFileName), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"http://localhost:1", "http://localhost:2"} {
		if _, got, err := c.parsed().chooseInstance(); err != nil || got.Address != want {
			t.Errorf("address %q, %v; want %q", got.Address, err, want)
		}
		c.connect("http://localhost:2", "u1", "Home")
	}
}

func TestConnectRefusals(t *testing.T) {
	c, s := newSignInCLI(t)
	for name, args := range map[string][]string{
		"empty name":     {"connect", s.url, "--yes", "--name", " "},
		"no scheme":      {"connect", "localhost:7744", "--yes"},
		"http elsewhere": {"connect", "http://example.com", "--yes"},
	} {
		if code, stdout, _ := c.run(args...); code != 13 || stdout != "" {
			t.Errorf("%s: %d, %q", name, code, stdout)
		}
	}
	s.wantRequests(t)
	s.identity = `{"data":{}}`
	if code, _, _ := c.run("connect", s.url, "--yes"); code != 10 {
		t.Errorf("not an instance: exit %d", code)
	}
	if known := c.known(); len(known) != 0 {
		t.Errorf("saved %+v", known)
	}
}

func TestConnectWarnsWhenAnotherInstanceAnswers(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u0", "Old")
	c.want([]string{"connect", s.url, "--yes"}, 0, "Connected to Home at "+s.url+" (ID u1)\n",
		"warning: another instance answers at "+s.url+" now: it was Old (ID u0)\n")
	c.want([]string{"connect", s.url, "--yes"}, 0, "Connected to Home at "+s.url+" (ID u1)\n", "")
}

func TestConnectShowsNoControlCharacters(t *testing.T) {
	c, s := newSignInCLI(t)
	c.terminal = true
	s.identity = `{"data":{"instance_uid":"u1\nAddress: x","name":"Ho\u001b[2J\nme"}}`
	_, _, stderr := (&signInRun{stdin: "n\n"}).run(c, "connect", s.url)
	if strings.Contains(stderr, "\x1b") || strings.Contains(stderr, "\nAddress: x") || strings.Contains(stderr, "\nme") {
		t.Errorf("stderr %q", stderr)
	}
}

func TestLogin(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	r := &signInRun{}
	code, stdout, stderr := r.run(c, "login")
	if code != 0 || stdout != "Signed in as alice\nas alice\n" {
		t.Fatalf("login: %d, %q, %q", code, stdout, stderr)
	}
	want := "To sign in to Home, open this link in a browser where you are signed in:\n\n  " + s.link +
		"\n\nApprove only if the page shows the code BCDF-GHJK. Waiting up to 10 minutes.\n"
	if stderr != want {
		t.Errorf("stderr %q\nwant %q", stderr, want)
	}
	if len(r.opened) != 1 || r.opened[0] != s.link {
		t.Errorf("opened %v", r.opened)
	}
	if c.humanToken() != storedHuman {
		t.Errorf("stored %q", c.humanToken())
	}
	if !strings.HasPrefix(s.label, "jobboard 1.0.0") {
		t.Errorf("client label = %q", s.label)
	}
	s.wantRequests(t, "POST cli-signins", "POST cli-signins/p1/collect", "POST cli-signins/p1/collect")
}

func TestLoginInJSONKeepsTheTokenOutOfTheOutput(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	code, stdout, stderr := (&signInRun{}).run(c, "login", "--json", "--quiet")
	if code != 0 || stdout != `{"contract":"1","ok":true,"acted_as":"alice","data":{"instance":"Home","account":"alice"}}`+"\n" {
		t.Errorf("login: %d, %q", code, stdout)
	}
	if !strings.Contains(stderr, s.link) || !strings.Contains(stderr, "BCDF-GHJK") {
		t.Errorf("stderr %q lacks the link or code", stderr)
	}
	if strings.Contains(stdout+stderr, storedHuman) || strings.Contains(stdout+stderr, "hush") {
		t.Error("the output holds a secret")
	}
}

func TestLoginEndsWithoutAToken(t *testing.T) {
	const expired = "error: identity not resolved: the sign-in expired before it was approved; run jobboard login again\n"
	for _, tc := range []struct {
		name, collect string
		wait          time.Duration
		code          int
		message       string
	}{
		{"expired", `{"data":{"status":"expired"}}`, 0, 8, expired},
		{"nobody answers in time", "", 300 * time.Millisecond, 8, expired},
		{"rejected", `{"data":{"status":"rejected"}}`, 0, 12, "error: not signed in: the sign-in was rejected in the browser\n"},
		{"no token", `{"data":{"status":"collected"}}`, 0, 8, "error: identity not resolved: the instance approved the sign-in without a token\n"},
		{"unknown status", `{"data":{"status":"odd"}}`, 0, 1, "error: not signed in: the instance answered with the unknown status \"odd\"\n"},
		{"refused", refusedWith("forbidden"), 0, 12, "error: forbidden\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newSignInCLI(t)
			c.connect(s.url, "u1", "Home")
			s.collects, s.hang = []string{tc.collect}, tc.collect == ""
			code, stdout, stderr := (&signInRun{wait: tc.wait}).run(c, "login")
			if code != tc.code || stdout != "" || !strings.HasSuffix(stderr, tc.message) {
				t.Errorf("%d, %q, %q; want %d, %q", code, stdout, stderr, tc.code, tc.message)
			}
			if c.humanToken() != "" {
				t.Errorf("stored %q", c.humanToken())
			}
		})
	}
}

func TestLoginGoesOnWithoutABrowser(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	const notice = "notice: the browser was not opened; open the link yourself\n"
	if code, _, stderr := (&signInRun{openFail: true}).run(c, "login"); code != 0 || !strings.HasSuffix(stderr, notice) {
		t.Errorf("no browser: %d, %q", code, stderr)
	}
	s.collects = []string{approvedAlice}
	s.link = "https://elsewhere.example/cli-signin/p1"
	r := &signInRun{}
	if code, _, stderr := r.run(c, "login"); code != 0 || !strings.HasSuffix(stderr, notice) || len(r.opened) != 0 {
		t.Errorf("foreign link: %d, %q, opened %v", code, stderr, r.opened)
	}
}

type fullCreds struct {
	*credstore.Memory
}

func (fullCreds) Set(string, string, string) error {
	return errors.New("full")
}

func TestLoginRevokesATokenItCannotStore(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	a, run := c.app("login")
	a.openBrowser = func(string) error { return nil }
	a.openCreds = func() (credstore.Store, error) { return fullCreds{c.creds}, nil }
	if code, _, stderr := run(); code != 8 || !strings.HasSuffix(stderr, "error: identity not resolved: the token cannot be stored: full\n") {
		t.Errorf("%d, %q", code, stderr)
	}
	s.wantRequests(t, "POST cli-signins", "POST cli-signins/p1/collect", "POST cli-signins/p1/collect", "GET whoami", "DELETE tokens/7")
}

func TestLogout(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	const nobody = "error: identity not resolved: nobody is signed in to this instance\n"
	c.want([]string{"logout"}, 8, "", nobody)
	s.wantRequests(t)
	c.store(credstore.HumanKey("u1"), storedHuman)
	c.want([]string{"logout"}, 0, "Signed out of Home\nas alice\n", "")
	s.wantRequests(t, "GET whoami", "DELETE tokens/7")
	c.want([]string{"logout"}, 8, "", nobody)
}

func TestLogoutDeletesATokenThatStoppedWorking(t *testing.T) {
	for _, code := range []string{"identity_not_resolved", "account_disabled"} {
		c, s := newSignInCLI(t)
		c.connect(s.url, "u1", "Home")
		c.store(credstore.HumanKey("u1"), storedHuman)
		s.whoAmI = refusedWith(code)
		c.want([]string{"logout", "--json"}, 0, `{"contract":"1","ok":true,"data":{"instance":"Home","revoked":false}}`+"\n", "")
		if c.humanToken() != "" {
			t.Errorf("%s: the token is still stored", code)
		}
	}
}

func TestLogoutKeepsATokenItCouldNotRevoke(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	c.store(credstore.HumanKey("u1"), storedHuman)
	s.revoke = refusedWith("maintenance")
	c.want([]string{"logout"}, 21, "", "error: maintenance\n")
	if c.humanToken() != storedHuman {
		t.Error("the token was deleted")
	}
}

func TestOnlyLinksOfTheInstanceAreOpened(t *testing.T) {
	for _, tc := range []struct {
		link, address string
		want          bool
	}{
		{"http://localhost:7744/cli-signin/p", "http://127.0.0.1:7744", true},
		{"http://localhost:7744/cli-signin/p", "http://[::1]:7744", true},
		{"https://board.example/cli-signin/p", "https://board.example", true},
		{"https://board.example:443/cli-signin/p", "https://board.example", true},
		{"http://localhost:7745/cli-signin/p", "http://localhost:7744", false},
		{"http://board.example/cli-signin/p", "https://board.example", false},
		{"https://evil.example/cli-signin/p", "https://board.example", false},
		{"https://board.example@evil.example/", "https://board.example", false},
		{"https://x@board.example/", "https://board.example", false},
		{"file:///C:/Windows/System32/calc.exe", "http://localhost:7744", false},
		{"javascript:alert(1)", "http://localhost:7744", false},
		{"", "http://localhost:7744", false},
	} {
		if got := onInstance(tc.link, tc.address); got != tc.want {
			t.Errorf("onInstance(%q, %q) = %v", tc.link, tc.address, got)
		}
	}
}

func TestBrowserCommand(t *testing.T) {
	const link = "http://localhost:7744/cli-signin/p"
	for goos, want := range map[string]string{
		"windows": "rundll32 url.dll,FileProtocolHandler " + link,
		"darwin":  "open " + link,
		"linux":   "xdg-open " + link,
	} {
		exe, args := browserCommand(goos, link)
		if got := strings.Join(append([]string{exe}, args...), " "); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
}
