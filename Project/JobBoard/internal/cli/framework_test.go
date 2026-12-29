package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/service"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/update"
)

type testCLI struct {
	t        *testing.T
	home     string
	dir      string
	creds    *credstore.Memory
	now      time.Time
	env      map[string]string
	terminal bool
	goos     string
	record   identity.Record
	branch   string
	gitDir   string
	stdin    string
	spawned  []helper.Session
	spawnErr error
	logins   *fakeLoginItems
	server   func(exe string, args, env []string) (int, error)
	soloWait time.Duration
	retry    time.Duration
	started  func(pid int) (time.Time, error)
	remotes  []string
	helper   error
	browse   func(link string) error
	changed  []string
	ignored  []string
	commits  [][]string
	noCommit error
	exe      string
	releases *update.Source
	path     []string
	pathErr  error

	realCaller bool
}

func newTestCLI(t *testing.T) *testCLI {
	t.Helper()
	c := &testCLI{t: t, home: t.TempDir(), dir: t.TempDir(), creds: credstore.NewMemory(), now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), env: map[string]string{}, logins: &fakeLoginItems{items: map[string]service.Item{}}, soloWait: soloWait, retry: soloRetry, exe: "/opt/jobboard", releases: noReleases()}
	t.Setenv(paths.HomeEnv, c.home)
	c.write(".git", "gitdir: elsewhere")
	return c
}

type noNetwork struct{}

func (noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: r}, nil
}

func noReleases() *update.Source {
	source := update.NewSource()
	source.HTTP = &http.Client{Transport: noNetwork{}}
	return source
}

func (c *testCLI) write(name, body string) {
	c.t.Helper()
	path := filepath.Join(c.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testCLI) connect(address, uid, name string) {
	c.t.Helper()
	if err := client.NewInstanceStore(c.home).SaveConfirmed(client.Instance{Address: address, UID: uid, Name: name}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testCLI) app(args ...string) (a *app, run func() (int, string, string)) {
	var stdout, stderr bytes.Buffer
	a = newApp(BuildInfo{Version: "1.0.0", Commit: "abc", Date: "today"}, &stdout, &stderr)
	a.workDir = func() (string, error) { return c.dir, nil }
	a.openCreds = func() (credstore.Store, error) { return c.creds, nil }
	a.now = func() time.Time { return c.now }
	a.environ = func() map[string]string { return c.env }
	a.interactive = func() bool { return c.terminal }
	a.stdoutTerm = func() bool { return c.terminal }
	if c.goos != "" {
		a.goos = c.goos
	}
	a.worktree = func(root string) identity.Worktree { return testWorktree{c, root} }
	a.checkout = func(string) checkout { return testCheckout{c} }
	if !c.realCaller {
		a.caller = func(map[string]string) (client.ClaimOptions, error) {
			return client.ClaimOptions{ProcessID: 7, ProcessStartedAt: c.now}, nil
		}
	}
	a.spawnHelper = func(s helper.Session) error {
		c.spawned = append(c.spawned, s)
		return c.spawnErr
	}
	a.loginItems = func() (service.Manager, error) { return c.logins, nil }
	a.program = func() (string, error) { return c.exe, nil }
	a.releases = c.releases
	a.leavePath = c.leavePath
	a.spawnServer = c.server
	a.soloWait = c.soloWait
	a.soloRetry = c.retry
	a.startTime = func(pid int) (time.Time, error) {
		if c.started == nil {
			return time.Time{}, errors.New("this process cannot be inspected")
		}
		return c.started(pid)
	}
	a.helperTest = func(context.Context) error { return c.helper }
	a.templates = doctorTemplates
	if c.browse != nil {
		a.openBrowser = c.browse
	}
	root := a.rootCommand(&stdout, &stderr)
	root.SetIn(strings.NewReader(c.stdin))
	return a, func() (int, string, string) {
		code := a.run(root, args)
		return code, stdout.String(), stderr.String()
	}
}

func (c *testCLI) leavePath(folder string) (bool, error) {
	if c.pathErr != nil {
		return false, c.pathErr
	}
	listed := len(c.path)
	c.path = slices.DeleteFunc(c.path, func(entry string) bool { return entry == folder })
	return len(c.path) < listed, nil
}

type testCheckout struct {
	c *testCLI
}

func (g testCheckout) Branch(context.Context) (string, error) {
	return g.c.branch, nil
}

func (g testCheckout) RemoteURLs(context.Context) ([]string, error) {
	return g.c.remotes, nil
}

func (g testCheckout) DefaultBranch(context.Context) (string, error) {
	return g.c.branch, nil
}

func (g testCheckout) Changed(context.Context, []string) ([]string, error) {
	return g.c.changed, nil
}

func (g testCheckout) Ignored(context.Context, []string) ([]string, error) {
	return g.c.ignored, nil
}

func (g testCheckout) Commit(_ context.Context, message string, paths []string) error {
	g.c.commits = append(g.c.commits, append([]string{message}, paths...))
	return g.c.noCommit
}

func (g testCheckout) OwnGitDir(context.Context) (string, error) {
	if g.c.gitDir == "" {
		return "", errors.New("no git here")
	}
	return g.c.gitDir, nil
}

type testWorktree struct {
	c    *testCLI
	root string
}

func (w testWorktree) Folder() string {
	return filepath.Base(w.root)
}

func (w testWorktree) Read(context.Context) (identity.Record, error) {
	return w.c.record, nil
}

func (w testWorktree) Reserve(context.Context) (func() error, error) {
	return func() error { return nil }, nil
}

func (w testWorktree) Save(_ context.Context, record identity.Record) error {
	w.c.record = record
	return nil
}

func (c *testCLI) store(key, secret string) {
	c.t.Helper()
	if err := c.creds.Set(credstore.Service, key, secret); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testCLI) run(args ...string) (int, string, string) {
	_, run := c.app(args...)
	return run()
}

func (c *testCLI) parsed(flags ...string) *app {
	c.t.Helper()
	a, run := c.app(append([]string{"version"}, flags...)...)
	if code, _, stderr := run(); code != 0 {
		c.t.Fatalf("version %v: exit %d, %s", flags, code, stderr)
	}
	return a
}

func (c *testCLI) want(args []string, code int, stdout, stderr string) {
	c.t.Helper()
	gotCode, gotOut, gotErr := c.run(args...)
	if gotCode != code || gotOut != stdout || gotErr != stderr {
		c.t.Errorf("%v = %d\nstdout %q\nstderr %q\nwant %d\nstdout %q\nstderr %q", args, gotCode, gotOut, gotErr, code, stdout, stderr)
	}
}

func serve(t *testing.T, recommended string, answer string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(client.HeaderRecommendedClientVersion, recommended)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(s.Close)
	return s
}

const healthy = `{"status":"ok"}`

func TestVersionJSON(t *testing.T) {
	newTestCLI(t).want([]string{"version", "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"version":"1.0.0","commit":"abc","built":"today"}}`+"\n", "")
}

func TestPing(t *testing.T) {
	c := newTestCLI(t)
	s := serve(t, "1.0.0", healthy)
	c.connect(s.URL, "u1", "Ho\x1b[2Jme")
	c.want([]string{"ping"}, 0, "Home at "+s.URL+": ok\n", "")
	c.want([]string{"--json", "ping"}, 0,
		`{"contract":"1","ok":true,"data":{"instance":"Ho\u001b[2Jme","address":"`+s.URL+`","status":"ok"}}`+"\n", "")
}

func TestPingShowsTheReasons(t *testing.T) {
	for name, tc := range map[string]struct{ answer, text, data string }{
		"ok":                 {healthy, "ok", `"status":"ok"`},
		"no reasons":         {`{"status":"degraded","reasons":[]}`, "degraded", `"status":"degraded"`},
		"one":                {`{"status":"degraded","reasons":["backup_overdue"]}`, "degraded (backup_overdue)", `"status":"degraded","reasons":["backup_overdue"]`},
		"several":            {`{"status":"degraded","reasons":["backup_overdue","writer_stuck"]}`, "degraded (backup_overdue, writer_stuck)", `"status":"degraded","reasons":["backup_overdue","writer_stuck"]`},
		"unknown":            {`{"status":"degraded","reasons":["moon_phase"]}`, "degraded (moon_phase)", `"status":"degraded","reasons":["moon_phase"]`},
		"control characters": {`{"status":"degraded","reasons":["a\u001b[2Jb\nc"]}`, "degraded (ab c)", `"status":"degraded","reasons":["a\u001b[2Jb\nc"]`},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestCLI(t)
			s := serve(t, "1.0.0", tc.answer)
			c.connect(s.URL, "u1", "Home")
			c.want([]string{"ping"}, 0, "Home at "+s.URL+": "+tc.text+"\n", "")
			c.want([]string{"ping", "--json"}, 0, `{"contract":"1","ok":true,"data":{"instance":"Home","address":"`+s.URL+`",`+tc.data+`}}`+"\n", "")
		})
	}
}

func TestPingFailures(t *testing.T) {
	c := newTestCLI(t)
	c.want([]string{"ping"}, 8, "", "error: identity not resolved: this machine is not connected to an instance yet\n")
	s := serve(t, "", healthy)
	c.connect(s.URL, "u1", "Home")
	c.want([]string{"ping", "--instance", "Work"}, 8, "", "error: identity not resolved: instance \"Work\" is not connected on this machine\n")
	s.Close()
	if code, stdout, stderr := c.run("ping"); code != 10 || stdout != "" || !strings.HasPrefix(stderr, "error: cannot reach the instance at ") {
		t.Errorf("down: %d, %q, %q", code, stdout, stderr)
	}
	if code, stdout, stderr := c.run("ping", "--json"); code != 10 || stderr != "" || !strings.HasPrefix(stdout, `{"contract":"1","ok":false,"error":{"code":"connection_error",`) {
		t.Errorf("down with --json: %d, %q, %q", code, stdout, stderr)
	}
}

func TestUsageErrorsExitWithOne(t *testing.T) {
	c := newTestCLI(t)
	c.want([]string{"version", "--nope"}, 1, "", "error: unknown flag: --nope\n")
	const envelope = `{"contract":"1","ok":false,"error":{"code":"unexpected","message":"unknown flag: --nope","details":{}}}` + "\n"
	c.want([]string{"version", "--nope", "--json"}, 1, envelope, "")
	c.want([]string{"version", "--nope", "--json=true"}, 1, envelope, "")
	c.want([]string{"version", "--nope", "--json=false"}, 1, "", "error: unknown flag: --nope\n")
	if code, stdout, stderr := c.run("--json", "no-such-command"); code != 1 || stderr != "" || !strings.Contains(stdout, `"code":"unexpected"`) {
		t.Errorf("unknown command: %d, %q, %q", code, stdout, stderr)
	}
}

func TestVersionNoticeAtMostOnceADay(t *testing.T) {
	c := newTestCLI(t)
	s := serve(t, "2.0.0", healthy)
	c.connect(s.URL, "u1", "Home")
	const notice = "notice: jobboard 1.0.0 is older than this instance recommends; upgrade to 2.0.0 or later\n"
	text := "Home at " + s.URL + ": ok\n"
	c.want([]string{"ping", "--quiet"}, 0, text, "")
	c.want([]string{"ping"}, 0, text, notice)
	c.want([]string{"ping"}, 0, text, "")
	c.now = c.now.Add(23 * time.Hour)
	c.want([]string{"ping"}, 0, text, "")
	c.now = c.now.Add(time.Hour)
	if _, stdout, stderr := c.run("ping", "--json"); stderr != notice || strings.Contains(stdout, "notice") {
		t.Errorf("after a day: %q, %q", stdout, stderr)
	}
	c.now = c.now.Add(-48 * time.Hour)
	c.want([]string{"ping"}, 0, text, notice)
}

func TestSignedInClientWritesAsTheAccount(t *testing.T) {
	c := newTestCLI(t)
	var token, source string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, source = r.Header.Get(client.HeaderAuthorization), r.Header.Get(client.HeaderTokenSource)
		_, _ = w.Write([]byte(`{"data":{"id":"GJ-1","title":"One"},"acted_as":"claude@x"}`))
	}))
	t.Cleanup(s.Close)
	c.connect(s.URL, "u1", "Home")
	if _, _, err := c.parsed().signedInClient(t.Context()); contract.CodeOf(err) != contract.IdentityNotResolved {
		t.Errorf("no identity: %v", err)
	}
	a, run := c.app("version", "--token", "secret")
	if code, _, stderr := run(); code != 0 {
		t.Fatal(stderr)
	}
	api, _, err := a.signedInClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	created, err := api.CreateTicket(t.Context(), "GJ", client.NewTicket{Title: "One"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.out.As(created.ActedAs).Ticket(created.Data); err != nil {
		t.Fatal(err)
	}
	if _, stdout, _ := run(); token != "Bearer secret" || source != "flag" || !strings.Contains(stdout, "\nas claude@x\n") {
		t.Errorf("token %q from %q, stdout %q", token, source, stdout)
	}
}

func TestChooseInstance(t *testing.T) {
	const config = ".jobboard/config.json"
	twoNames := []client.Instance{{Address: "http://localhost:1", UID: "u1", Name: "A"}, {Address: "http://localhost:2", UID: "u1", Name: "B"}}
	for _, tc := range []struct {
		name, config, flag, want string
		known                    []client.Instance
	}{
		{name: "the only one", known: []client.Instance{{Address: "http://localhost:1", UID: "u1", Name: "A"}}, want: "http://localhost:1"},
		{name: "same instance at two addresses", known: []client.Instance{{Address: "http://localhost:1", UID: "u1", Name: "A"}, {Address: "http://127.0.0.1:1", UID: "u1", Name: "A"}}, want: "http://127.0.0.1:1"},
		{name: "flag names one of two names of an instance", known: twoNames, flag: "A", want: "http://localhost:1"},
		{name: "repository name is one of two names of an instance", known: twoNames, config: `{"instance":"A"}`, want: "http://localhost:1"},
		{name: "repository uid of an instance with two names", known: twoNames, config: `{"instance":"A","instance_uid":"u1"}`, want: "http://localhost:2"},
		{name: "several and no choice", known: twoInstances("A", "B")},
		{name: "flag", known: twoInstances("A", "B"), flag: "B", want: "http://localhost:2"},
		{name: "flag beats the repository", known: twoInstances("A", "B"), flag: "B", config: `{"instance":"A"}`, want: "http://localhost:2"},
		{name: "flag names two instances", known: twoInstances("A", "A"), flag: "A"},
		{name: "repository name", known: twoInstances("A", "B"), config: `{"instance":"B"}`, want: "http://localhost:2"},
		{name: "repository uid beats the name", known: twoInstances("A", "A"), config: `{"instance":"A","instance_uid":"u2"}`, want: "http://localhost:2"},
		{name: "repository instance not connected", known: twoInstances("A", "B"), config: `{"instance":"A","instance_uid":"u9","address":"http://localhost:9"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCLI(t)
			for _, i := range tc.known {
				c.connect(i.Address, i.UID, i.Name)
			}
			if tc.config != "" {
				c.write(config, tc.config)
			}
			_, got, err := c.parsed("--instance", tc.flag).chooseInstance()
			if got.Address != tc.want {
				t.Errorf("address %q, %v; want %q", got.Address, err, tc.want)
			}
			if tc.want == "" && contract.CodeOf(err) != contract.IdentityNotResolved {
				t.Errorf("err = %v, want identity_not_resolved", err)
			}
		})
	}
}

func twoInstances(first, second string) []client.Instance {
	return []client.Instance{{Address: "http://localhost:1", UID: "u1", Name: first}, {Address: "http://localhost:2", UID: "u2", Name: second}}
}

func TestBoard(t *testing.T) {
	c := newTestCLI(t)
	refused := func(why string) {
		t.Helper()
		if board, err := c.parsed().chosenBoard(); board != "" || contract.CodeOf(err) != contract.InvalidInput {
			t.Errorf("%s: %q, %v; want invalid_input", why, board, err)
		}
	}
	want := func(board string, flags ...string) {
		t.Helper()
		if got, err := c.parsed(flags...).chosenBoard(); got != board || err != nil {
			t.Errorf("board = %q, %v; want %q", got, err, board)
		}
	}
	refused("no configuration")
	c.write(".jobboard/config.json", `{"board":`)
	refused("broken configuration")
	want("XY", "--board", "XY")
	want("XY", "--board", " xy ")
	c.write(".jobboard/config.json", `{"board":"GJ"}`)
	want("GJ")
	want("XY", "--board", "XY")
	want("XY", "--board", " xy ")
	c.write("deep/down/file", "")
	c.dir = filepath.Join(c.dir, "deep", "down")
	want("GJ")
	c.write(".git", "gitdir: nested")
	refused("a nested repository without configuration")
}

func TestServerCommandsAnswerInJSON(t *testing.T) {
	c := newTestCLI(t)
	newMaintenanceDataDir(t, filepath.Join(c.home, "instances", "default"), true)
	c.want([]string{"server", "maintenance", "on", "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"maintenance":true,"changed":true}}`+"\n", "")
	if code, stdout, _ := c.run("server", "recovery-code", "nobody", "--json"); code != 2 || !strings.Contains(stdout, `"code":"not_found"`) {
		t.Errorf("recovery-code: %d, %q", code, stdout)
	}
	saved := runInstance
	t.Cleanup(func() { runInstance = saved })
	runInstance = func(_ context.Context, cfg instance.Config) error {
		_, err := io.WriteString(cfg.Stdout, "Bootstrap code: X\n")
		return err
	}
	c.want([]string{"server", "run", "--json"}, 0, `{"contract":"1","ok":true,"data":{"status":"stopped"}}`+"\n", "Bootstrap code: X\n")
	c.want([]string{"server", "run"}, 0, "Bootstrap code: X\n", "")
}

func TestCommandGroupsNeedAKnownSubcommand(t *testing.T) {
	c := newTestCLI(t)
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"server", "nonsense"}, `unknown command "nonsense" for "jobboard server"`},
		{[]string{"server", "maintenance", "onn"}, `unknown command "onn" for "jobboard server maintenance"`},
		{[]string{"completion", "nonsense"}, `unknown command "nonsense" for "jobboard completion"`},
	} {
		c.want(tc.args, 1, "", "error: "+tc.message+"\n")
		c.want(append(tc.args, "--json"), 1, unexpectedJSON(t, tc.message), "")
	}
	for _, group := range []string{"", "server", "server maintenance", "server github", "completion"} {
		args := strings.Fields(group)
		if code, stdout, stderr := c.run(args...); code != 0 || !strings.Contains(stdout, "Usage:") || stderr != "" {
			t.Errorf("%q: %d, %q, %q; want the help text", group, code, stdout, stderr)
		}
		path := strings.TrimSpace("jobboard " + group)
		c.want(append(args, "--json"), 1, unexpectedJSON(t, `subcommand required: run "`+path+` --help" for the list`), "")
	}
}

func unexpectedJSON(t *testing.T, message string) string {
	t.Helper()
	quoted, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return `{"contract":"1","ok":false,"error":{"code":"unexpected","message":` + string(quoted) + `,"details":{}}}` + "\n"
}

func TestRateLimitWaitIsNoticed(t *testing.T) {
	c := newTestCLI(t)
	refuse := false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if refuse = !refuse; refuse {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"slow down"}}`))
			return
		}
		_, _ = w.Write([]byte(healthy))
	}))
	t.Cleanup(s.Close)
	c.connect(s.URL, "u1", "Home")
	text := "Home at " + s.URL + ": ok\n"
	if code, stdout, stderr := c.run("ping"); code != 0 || stdout != text || !strings.HasPrefix(stderr, "notice: rate limited; trying again in ") {
		t.Errorf("ping: %d, %q, %q", code, stdout, stderr)
	}
	c.want([]string{"ping", "--quiet"}, 0, text, "")
}

func TestVersionNoticeIsNotRepeatedAfterClientTooOld(t *testing.T) {
	c := newTestCLI(t)
	s := serve(t, "2.0.0", healthy)
	c.connect(s.URL, "u1", "Home")
	a, _ := c.app()
	api, _, err := a.publicClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.versionNotice(&client.Error{Code: contract.ClientTooOld, Message: "client too old"})
	if _, err := os.Stat(filepath.Join(c.home, noticeFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("client_too_old used up the daily notice: %v", err)
	}
	a.versionNotice(errors.New("other"))
	if _, err := os.Stat(filepath.Join(c.home, noticeFile)); err != nil {
		t.Errorf("another failure: %v", err)
	}
}

func TestUnconnectedRepositoryInstanceIsNamed(t *testing.T) {
	c := newTestCLI(t)
	c.write(".jobboard/config.json", `{"instance_uid":"u9"}`)
	c.want([]string{"ping"}, 8, "", "error: identity not resolved: instance \"u9\", which this repository uses, is not connected on this machine; "+
		"a human must run \"jobboard connect <address>\" or \"jobboard init\" in a terminal\n")
}
