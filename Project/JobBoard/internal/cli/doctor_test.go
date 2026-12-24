package cli

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

func doctorTemplates() ([]repoinit.Template, error) {
	return []repoinit.Template{
		{Product: repoinit.CommonProduct, Path: ".gitignore", Kind: repoinit.KindSection, Content: "/.jobboard/local/\n"},
		{Product: repoinit.CommonProduct, Path: ".jobboard/start.sh", Content: "#!/bin/sh\necho start\n"},
	}, nil
}

func (c *testCLI) installIntegration(address, uid, version string) {
	c.t.Helper()
	templates, _ := doctorTemplates()
	plan, err := repoinit.PlanInstall(c.dir, templates, repoinit.Config{
		Board: "GJ", Instance: "Home", InstanceUID: uid, Address: address, IntegrationVersion: version,
	})
	if err != nil {
		c.t.Fatal(err)
	}
	if err := plan.Apply(plan.Operations[len(plan.Operations)-1].Path); err != nil {
		c.t.Fatal(err)
	}
}

type doctorSetup struct {
	*testCLI
	answers map[string]string
	minimum string
	advised string
	seen    []string
	address string
}

func newDoctorSetup(t *testing.T) *doctorSetup {
	t.Helper()
	c := newTestCLI(t)
	d := &doctorSetup{testCLI: c, minimum: "0.1.0", advised: "1.0.0", answers: map[string]string{
		"instance":           `{"data":{"instance_uid":"u1","name":"Home"}}`,
		"whoami as human":    `{"data":{"account":"alice","kind":"human","boards":["GJ"]}}`,
		"whoami as agent":    `{"data":{"account":"claude@x","kind":"agent","boards":["GJ"],"worktree_uid":"w1"}}`,
		"boards/GJ as human": `{"data":{"key":"GJ","name":"Giraffe","repository":"Zoo/Giraffe"}}`,
		"boards/GJ as agent": `{"data":{"key":"GJ","name":"Giraffe"}}`,
		"enroll/check":       checkedCredential("GJ", "active", "2027-01-20T10:00:00Z"),
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := strings.TrimPrefix(r.URL.Path, "/api/v1/") + strings.Replace(r.Header.Get(client.HeaderAuthorization), "Bearer", " as", 1)
		d.seen = append(d.seen, request)
		w.Header().Set(client.HeaderMinClientVersion, d.minimum)
		w.Header().Set(client.HeaderRecommendedClientVersion, d.advised)
		answer, ok := d.answers[request]
		if !ok {
			answer = refusedWith("not_found")
		}
		if strings.HasPrefix(answer, `{"error"`) {
			w.WriteHeader(http.StatusForbidden)
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	d.address = server.URL
	c.connect(server.URL, "u1", "Home")
	c.installIntegration(server.URL, "u1", "1.0.0")
	c.store(credstore.HumanKey("u1"), "human")
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_1")
	c.remotes = []string{"https://github.com/me/fork.git", "git@github.com:zoo/giraffe.git"}
	c.terminal, c.goos = true, "windows"
	return d
}

func checkedCredential(board, status, expires string) string {
	return `{"data":{"board":"` + board + `","status":"` + status + `","expires_at":"` + expires + `","max_uses":50,"use_count":3}}`
}

func (d *doctorSetup) healthy() string {
	return "✓ instance: Home at " + d.address + " (ID u1)\n" +
		"✓ client version: jobboard 1.0.0\n" +
		"✓ worktree identity: none yet, an agent gets one with its first command\n" +
		"✓ sign in: alice (human)\n" +
		"✓ board: GJ Giraffe, linked to Zoo/Giraffe\n" +
		"✓ enrollment credential: works for board GJ until 2027-01-20T10:00:00Z, 3 of 50 uses\n" +
		"✓ integration files: all present, version 1.0.0\n" +
		"✓ heartbeat helper: can run\n" +
		"✓ all 8 checks passed\n"
}

func TestDoctorOfAHealthySetup(t *testing.T) {
	d := newDoctorSetup(t)
	d.want([]string{"doctor"}, 0, d.healthy(), "")
	if want := "instance, whoami as human, boards/GJ as human, enroll/check"; strings.Join(d.seen, ", ") != want {
		t.Errorf("requests = %q, want %s", d.seen, want)
	}
	d.want([]string{"doctor", "--fix"}, 0, d.healthy(), "")
	d.goos = "linux"
	d.want([]string{"doctor"}, 0, strings.ReplaceAll(d.healthy(), "✓", "ok"), "")
	d.record = identity.Record{WorktreeID: "w1", InstanceUID: "u1"}
	d.store(credstore.WorktreeKey("w1"), "agent")
	_, stdout, _ := d.run("doctor")
	for _, line := range []string{"ok worktree identity: claude@x\n", "ok sign in: claude@x (agent)\n", "ok board: GJ Giraffe, not linked to a GitHub repository\n", "ok all 8 checks passed\n"} {
		if !strings.Contains(stdout, line) {
			t.Errorf("as an agent = %s\nwant %q", stdout, line)
		}
	}
}

func TestDoctorJSON(t *testing.T) {
	d := newDoctorSetup(t)
	code, stdout, stderr := d.run("doctor", "--json")
	const start = `{"contract":"1","ok":true,"data":{"result":"ok","checks":[{"name":"instance","status":"ok","message":"Home at `
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, start) || strings.Count(stdout, `"name":`) != 8 {
		t.Errorf("healthy = %d, %q, %q", code, stdout, stderr)
	}
	d.answers["enroll/check"] = checkedCredential("GJ", "active", "2026-12-24T10:00:00Z")
	d.helper = errors.New("no processes")
	code, stdout, stderr = d.run("doctor", "--json")
	const soon = `{"name":"enrollment_credential","status":"warning","message":"it expires soon, 2026-12-24T10:00:00Z","suggestion":"a signed-in human can create a new one with \"jobboard enrollment create --save --board GJ\"","fixable":true,"fixed":false}`
	const end = `{"name":"heartbeat_helper","status":"failed","message":"no processes","suggestion":"\"jobboard __heartbeat --selftest\" shows what it needs","fixable":false,"fixed":false}]},"error":{"code":"setup_problem","message":"2 of 8 checks need attention","details":{}}}` + "\n"
	if code != 27 || stderr != "" || !strings.HasPrefix(stdout, `{"contract":"1","ok":false,"data":{"result":"failed","checks":[`) || !strings.Contains(stdout, soon) || !strings.HasSuffix(stdout, end) {
		t.Errorf("unhealthy = %d, %s, %q", code, stdout, stderr)
	}
	if !json.Valid([]byte(stdout)) || strings.Count(stdout, "\n") != 1 {
		t.Errorf("not one JSON object: %q", stdout)
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(d *doctorSetup)
		want  []string
	}{
		{"not connected", func(d *doctorSetup) {
			if err := os.Remove(filepath.Join(d.home, client.InstancesFileName)); err != nil {
				d.t.Fatal(err)
			}
		}, []string{
			"✗ instance: identity not resolved: instance \"Home\", which this repository uses, is not connected on this machine; connect with",
			"! client version: not checked: ", "! sign in: not checked: ", "! board: not checked: ", "! enrollment credential: not checked: ",
			"✗ 5 of 8 checks need attention; \"jobboard doctor --fix\" offers to fix 1\n",
		}},
		{"unreachable", func(d *doctorSetup) {
			d.answers["instance"] = refusedWith("internal")
		}, []string{"✗ instance: Home does not answer: internal; check the address", "! enrollment credential: not checked"}},
		{"another instance", func(d *doctorSetup) { d.answers["instance"] = `{"data":{"instance_uid":"u2","name":"Fake"}}` }, []string{
			"✗ instance: another instance answers at ", "its ID is u2, but you confirmed u1", "! sign in: not checked: the instance is not available\n",
		}},
		{"client too old", func(d *doctorSetup) { d.minimum, d.advised = "1.0.1", "1.2.0" }, []string{
			"✗ client version: jobboard 1.0.0 is too old for this instance, which refuses its changes; upgrade to 1.0.1 or later\n",
			"! enrollment credential: not checked: client too old",
		}},
		{"client behind", func(d *doctorSetup) { d.advised = "1.2.0" }, []string{
			"! client version: jobboard 1.0.0 is older than this instance recommends; upgrade to 1.2.0 or later\n", "! 1 of 8 checks needs attention\n",
		}},
		{"nobody signed in", func(d *doctorSetup) {
			d.store(credstore.HumanKey("u1"), "")
		}, []string{"✗ sign in: identity not resolved: no token is given and nobody is signed in", "sign in with \"jobboard login\"\n", "! board: not checked: it needs a sign-in that passes its check\n", "✓ enrollment credential: "}},
		{"sign-in revoked", func(d *doctorSetup) { d.answers["whoami as human"] = refusedWith("identity_not_resolved") }, []string{
			"✗ sign in: the instance does not accept the token; sign in with",
		}},
		{"account disabled", func(d *doctorSetup) { d.answers["whoami as human"] = refusedWith("account_disabled") }, []string{"✗ sign in: account_disabled\n"}},
		{"agent without an account", func(d *doctorSetup) { d.env[identity.AgentEnv] = "robot" }, []string{
			"✓ worktree identity: none yet", "✗ sign in: not enrolled: this worktree's agent has no account token yet; enroll it with \"jobboard enroll\"\n",
		}},
		{"no board", func(d *doctorSetup) { d.answers["boards/GJ as human"] = refusedWith("not_found") }, []string{"✗ board: board GJ does not exist, or alice is not a member of it\n"}},
		{"archived board", func(d *doctorSetup) {
			d.answers["boards/GJ as human"] = `{"data":{"key":"GJ","name":"Giraffe","archived":true}}`
		}, []string{"! board: board GJ is archived; a human can restore it with"}},
		{"board of another repository", func(d *doctorSetup) { d.remotes = []string{"https://github.com/zoo/giraffe2"} }, []string{
			"! board: GJ Giraffe, linked to Zoo/Giraffe, but no git remote of this repository points there\n",
		}},
		{"no credential", func(d *doctorSetup) {
			if err := d.creds.Delete(credstore.Service, credstore.EnrollKey("u1", "GJ")); err != nil {
				d.t.Fatal(err)
			}
		}, []string{"✗ enrollment credential: this machine has none for board GJ, so new agents cannot enroll; a signed-in human can create a new one"}},
		{"unknown credential", func(d *doctorSetup) { d.answers["enroll/check"] = refusedWith("not_enrolled") }, []string{"✗ enrollment credential: not_enrolled; "}},
		{"expired credential", func(d *doctorSetup) {
			d.answers["enroll/check"] = checkedCredential("GJ", "expired", "2026-12-23T09:00:00Z")
		}, []string{"✗ enrollment credential: it expired 2026-12-23T09:00:00Z; "}},
		{"used-up credential", func(d *doctorSetup) {
			d.answers["enroll/check"] = checkedCredential("GJ", "exhausted", "2027-01-20T10:00:00Z")
		}, []string{"✗ enrollment credential: all its 50 uses are spent; "}},
		{"revoked credential", func(d *doctorSetup) {
			d.answers["enroll/check"] = checkedCredential("GJ", "revoked", "2027-01-20T10:00:00Z")
		}, []string{"✗ enrollment credential: it is revoked; "}},
		{"credential of another board", func(d *doctorSetup) {
			d.answers["enroll/check"] = checkedCredential("XY", "active", "2027-01-20T10:00:00Z")
		}, []string{"✗ enrollment credential: the stored credential is for board XY, not GJ; "}},
		{"credential expires in 7 days", func(d *doctorSetup) {
			d.answers["enroll/check"] = checkedCredential("GJ", "active", "2026-12-30T10:00:00Z")
		}, []string{"! enrollment credential: it expires soon, 2026-12-30T10:00:00Z; "}},
		{"credential expires in more than 7 days", func(d *doctorSetup) {
			d.answers["enroll/check"] = checkedCredential("GJ", "active", "2026-12-30T10:00:01Z")
		}, []string{"✓ enrollment credential: "}},
		{"outdated integration", func(d *doctorSetup) { d.installIntegration(d.address, "u1", "0.9.0") }, []string{
			"! integration files: version 0.9.0 is not the version of this jobboard, 1.0.0; update them with \"jobboard repo upgrade\"\n",
		}},
		{"newer integration", func(d *doctorSetup) { d.installIntegration(d.address, "u1", "1.1.0") }, []string{"! integration files: version 1.1.0 is newer than this jobboard 1.0.0; upgrade jobboard"}},
		{"missing file", func(d *doctorSetup) {
			if err := os.Remove(filepath.Join(d.dir, ".jobboard", "start.sh")); err != nil {
				d.t.Fatal(err)
			}
		}, []string{"✗ integration files: missing: .jobboard/start.sh; "}},
		{"changed file", func(d *doctorSetup) { d.write(".jobboard/start.sh", "mine") }, []string{"! integration files: changed since they were installed: .jobboard/start.sh; "}},
		{"not set up", func(d *doctorSetup) {
			if err := os.Remove(filepath.Join(d.dir, ".jobboard", "config.json")); err != nil {
				d.t.Fatal(err)
			}
		}, []string{"✗ board: no board chosen: ", "! enrollment credential: not checked: no board is chosen\n", "✗ integration files: JobBoard is not set up in this repository; set it up with \"jobboard init\"\n"}},
		{"broken configuration", func(d *doctorSetup) { d.write(".jobboard/config.json", "{") }, []string{"✗ instance: the repository configuration ", "✗ integration files: "}},
		{"outside a repository", func(d *doctorSetup) { d.dir = d.t.TempDir() }, []string{
			"✓ worktree identity: none, this folder is not in a git worktree\n", "✗ integration files: this folder is not in a git repository\n",
		}},
		{"no helper", func(d *doctorSetup) { d.helper = errors.New("no processes") }, []string{"✗ heartbeat helper: no processes; "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDoctorSetup(t)
			tc.setup(d)
			code, stdout, stderr := d.run("doctor")
			if wantCode := map[bool]int{true: 27, false: 0}[strings.Contains(stdout, "attention")]; code != wantCode || stderr != "" || strings.Count(stdout, "\n") != 9 {
				t.Errorf("exit %d, want %d; stderr %q; stdout\n%s", code, wantCode, stderr, stdout)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("no %q in\n%s", want, stdout)
				}
			}
		})
	}
}

func TestDoctorOutsideATerminalDoesNotBlameTheSignIn(t *testing.T) {
	d := newDoctorSetup(t)
	d.terminal = false
	want := strings.NewReplacer(
		"✓ sign in: alice (human)\n", "! sign in: not checked: a person's sign-in is only used in an interactive terminal; run \"jobboard doctor\" in a terminal, or pass --token\n",
		"✓ board: GJ Giraffe, linked to Zoo/Giraffe\n", "! board: not checked: it needs a sign-in that passes its check\n",
		"✓ all 8 checks passed\n", "! 2 of 8 checks need attention\n",
	).Replace(d.healthy())
	d.want([]string{"doctor"}, 27, want, "")
	if got := strings.Join(d.seen, ", "); got != "instance, enroll/check" {
		t.Errorf("requests = %s", got)
	}
	code, stdout, stderr := d.run("doctor", "--json")
	const signIn = `{"name":"sign_in","status":"warning","message":"not checked: a person's sign-in is only used in an interactive terminal","suggestion":"run \"jobboard doctor\" in a terminal, or pass --token","fixable":false,"fixed":false}`
	if code != 27 || stderr != "" || !strings.Contains(stdout, `"data":{"result":"warning",`) || !strings.Contains(stdout, signIn) || strings.Contains(stdout, `"fixable":true`) {
		t.Errorf("--json = %d, %s, %q", code, stdout, stderr)
	}
	d.want([]string{"doctor", "--token", "human"}, 0, d.healthy(), "")
}

func TestDoctorSendsAnAgentsHumanElsewhereToRenew(t *testing.T) {
	d := newDoctorSetup(t)
	d.record = identity.Record{WorktreeID: "w1", InstanceUID: "u1"}
	d.store(credstore.WorktreeKey("w1"), "agent")
	d.answers["enroll/check"] = refusedWith("not_enrolled")
	const want = "✗ enrollment credential: not_enrolled; a signed-in human can create a new one outside this agent's worktree, for example in the main checkout, with \"jobboard enrollment create --save --board GJ\"\n✓"
	if code, stdout, _ := d.run("doctor"); code != 27 || !strings.Contains(stdout, want) || strings.Contains(stdout, "offers to fix") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
}

func TestDoctorSendsNoTokenToAnotherInstance(t *testing.T) {
	d := newDoctorSetup(t)
	d.record = identity.Record{WorktreeID: "w1", InstanceUID: "u1"}
	d.store(credstore.WorktreeKey("w1"), "agent")
	d.answers["instance"] = `{"data":{"instance_uid":"u2","name":"Fake"}}`
	if code, _, _ := d.run("doctor"); code != 27 || strings.Join(d.seen, ", ") != "instance" {
		t.Errorf("exit %d, requests %q", code, d.seen)
	}
}

func TestDoctorChecksTheWorktreesAgent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		record  identity.Record
		token   string
		answer  string
		want    string
		fixable bool
	}{
		{"other instance", identity.Record{WorktreeID: "w1", InstanceUID: "u2"}, "agent", "", "✗ worktree identity: this worktree's agent is enrolled on another instance; forget it with", false},
		{"no token", identity.Record{WorktreeID: "w1", InstanceUID: "u1"}, "", "", "✗ worktree identity: the token of this worktree's agent is missing on this machine; ", true},
		{"disabled", identity.Record{WorktreeID: "w1", InstanceUID: "u1"}, "agent", refusedWith("account_disabled"), "✗ worktree identity: the account of this worktree's agent is disabled; ", true},
		{"revoked", identity.Record{WorktreeID: "w1", InstanceUID: "u1"}, "agent", refusedWith("identity_not_resolved"), "✗ worktree identity: the instance does not accept the token of this worktree's agent; ", true},
		{"other worktree", identity.Record{WorktreeID: "w2", InstanceUID: "u1"}, "agent", "", "✗ worktree identity: the stored token belongs to claude@x, not to this worktree's agent; ", true},
		{"not answering", identity.Record{WorktreeID: "w1", InstanceUID: "u1"}, "agent", refusedWith("internal"), "! worktree identity: not checked: internal\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDoctorSetup(t)
			d.record = tc.record
			if tc.token != "" {
				d.store(credstore.WorktreeKey(tc.record.WorktreeID), tc.token)
			}
			if tc.answer != "" {
				d.answers["whoami as agent"] = tc.answer
			}
			code, stdout, stderr := d.run("doctor")
			if code != 27 || stderr != "" || !strings.Contains(stdout, tc.want) || strings.Contains(stdout, "offers to fix 1\n") != tc.fixable {
				t.Errorf("exit %d, %q\n%s\nwant %q", code, stderr, stdout, tc.want)
			}
		})
	}
}

func TestDoctorFixNeedsATerminal(t *testing.T) {
	d := newDoctorSetup(t)
	d.terminal = false
	d.want([]string{"doctor", "--fix"}, 13, "", "error: --fix asks before each fix, so it needs a terminal\n")
}

func TestDoctorLeavesWhatIsDeclined(t *testing.T) {
	d := newDoctorSetup(t)
	d.installIntegration(d.address, "u1", "0.9.0")
	d.answers["enroll/check"] = checkedCredential("GJ", "active", "2026-12-24T10:00:00Z")
	config := filepath.Join(d.dir, ".jobboard", "config.json")
	before, err := os.ReadFile(filepath.Clean(config))
	if err != nil {
		t.Fatal(err)
	}
	for _, answers := range []string{"", "n\nno\n", "n\ny\nn\n"} {
		d.stdin, d.seen = answers, nil
		code, stdout, stderr := d.run("doctor", "--fix")
		if code != 27 || !strings.HasSuffix(stdout, "! 2 of 8 checks need attention\n") || !strings.Contains(stderr, "[y/N]") {
			t.Errorf("%q: exit %d, %q\n%s", answers, code, stderr, stdout)
		}
		if after, err := os.ReadFile(filepath.Clean(config)); err != nil || string(after) != string(before) {
			t.Errorf("%q changed the configuration: %v", answers, err)
		}
		if strings.Contains(strings.Join(d.seen, ","), "enrollment-credentials") {
			t.Errorf("%q: requests %q", answers, d.seen)
		}
	}
}

func TestDoctorConnectsOnlyToTheRepositorysInstance(t *testing.T) {
	d := newDoctorSetup(t)
	forget := func() {
		if err := os.Remove(filepath.Join(d.home, client.InstancesFileName)); err != nil {
			t.Fatal(err)
		}
		d.seen, d.stdin = nil, "y\n"
	}
	forget()
	d.stdin = "n\n"
	if code, _, stderr := d.run("doctor", "--fix"); code != 27 || len(d.seen) != 0 || !strings.Contains(stderr, "Connect to \"Home\" (ID u1) at "+d.address+", the address this repository suggests? [y/N]") {
		t.Errorf("declined: exit %d, requests %q, %q", code, d.seen, stderr)
	}
	d.stdin = "y\n"
	if code, stdout, _ := d.run("doctor", "--fix"); code != 0 || stdout != d.healthy() || len(d.known()) != 1 {
		t.Errorf("connected: exit %d, known %v\n%s", code, d.known(), stdout)
	}
	forget()
	d.answers["instance"] = `{"data":{"instance_uid":"u2","name":"Fake"}}`
	if code, _, stderr := d.run("doctor", "--fix"); code != 27 || len(d.known()) != 0 || !strings.Contains(stderr, "warning: not fixed: another instance answers at") {
		t.Errorf("another instance: exit %d, known %v, %q", code, d.known(), stderr)
	}
}

func TestDoctorUpgradesTheIntegration(t *testing.T) {
	d := newDoctorSetup(t)
	d.installIntegration(d.address, "u1", "0.9.0")
	d.write(".jobboard/start.sh", "mine")
	d.stdin = "y\ny\nn\n"
	code, stdout, stderr := d.run("doctor", "--fix")
	if code != 27 || !strings.Contains(stdout, "! integration files: changed since they were installed: .jobboard/start.sh; ") || !strings.Contains(stderr, "Replace your version of .jobboard/start.sh? [y/N]") {
		t.Fatalf("keeping my file: exit %d, %q\n%s", code, stderr, stdout)
	}
	d.stdin = "y\ny\ny\n"
	if code, stdout, _ := d.run("doctor", "--fix"); code != 0 || stdout != d.healthy() {
		t.Errorf("replacing it: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := d.run("doctor", "--fix", "--json"); code != 0 || strings.Contains(stdout, `"fixed":true`) {
		t.Errorf("a second run: exit %d, %s", code, stdout)
	}
}

func TestDoctorFixesARealSetup(t *testing.T) {
	u := signInToAnInstance(t)
	u.do("Created board GJ\n", "board", "create", "gj", "--name", "Giraffe")
	known := u.known()[0]
	u.goos = "windows"
	u.now = time.Now()
	u.installIntegration(known.Address, known.UID, "0.9.0")
	if err := u.creds.Delete(credstore.Service, credstore.HumanKey(known.UID)); err != nil {
		t.Fatal(err)
	}
	u.browse = func(link string) error {
		id := link[strings.LastIndex(link, "/")+1:]
		if strings.Contains(link, "/step-up/") {
			approveStepUp(t, u.dir, link)
			return nil
		}
		var decided any
		u.web.post("/cli-signins/"+id+"/approve", map[string]string{}, &decided)
		return nil
	}
	code, stdout, stderr := u.run("doctor")
	if code != 27 || strings.Count(stdout, "✗") != 3 || !strings.Contains(stdout, "✓ client version: jobboard 1.0.0\n") {
		t.Fatalf("before = %d, %q\n%s", code, stderr, stdout)
	}
	u.stdin = "y\ny\ny\ny\n"
	code, stdout, stderr = u.run("doctor", "--fix")
	if code != 0 || !strings.HasSuffix(stdout, "✓ all 8 checks passed\nas alice\n") {
		t.Fatalf("fixing = %d, %q\n%s", code, stderr, stdout)
	}
	if secret, err := u.creds.Get(credstore.Service, credstore.EnrollKey(known.UID, "GJ")); err != nil || strings.Contains(stdout+stderr, secret) {
		t.Errorf("the credential was not stored or was printed: %v", err)
	}
	u.stdin = ""
	u.env[identity.AgentEnv] = "robot"
	if code, _, stderr := u.run("enroll"); code != 0 {
		t.Fatalf("enroll = %d, %q", code, stderr)
	}
	if code, stdout, _ := u.run("doctor"); code != 0 || !strings.Contains(stdout, "✓ worktree identity: robot\n") {
		t.Errorf("as an agent = %d\n%s", code, stdout)
	}
	if err := u.creds.Delete(credstore.Service, credstore.WorktreeKey(u.record.WorktreeID)); err != nil {
		t.Fatal(err)
	}
	u.stdin = "y\n"
	if code, stdout, stderr := u.run("doctor", "--fix"); code != 0 || !strings.Contains(stdout, "✓ worktree identity: robot-2\n") || !strings.HasSuffix(stdout, "\nas robot-2\n") {
		t.Errorf("enrolling again = %d, %q\n%s", code, stderr, stdout)
	}
}
