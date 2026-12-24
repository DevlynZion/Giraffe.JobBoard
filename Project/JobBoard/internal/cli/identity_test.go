package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

type accountServer struct {
	accounts map[string]client.Identity
	disabled map[string]bool
	sources  []string
	enrolled []client.Enrollment
}

func (s *accountServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, body any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	refuse := func(status int, code string) {
		reply(status, map[string]any{"error": map[string]any{"code": code, "message": code}})
	}
	if r.URL.Path == "/api/v1/enroll" {
		var enrollment client.Enrollment
		_ = json.NewDecoder(r.Body).Decode(&enrollment)
		if enrollment.Credential != "jbe_good" {
			refuse(http.StatusForbidden, "not_enrolled")
			return
		}
		s.enrolled = append(s.enrolled, enrollment)
		created := client.Enrolled{Account: "claude@new", WorktreeUID: "w_new", Token: "jbt_new"}
		s.accounts[created.Token] = client.Identity{Account: created.Account, Kind: "agent", Boards: []string{"GJ"}, WorktreeUID: created.WorktreeUID}
		reply(http.StatusCreated, map[string]any{"data": created, "acted_as": created.Account})
		return
	}
	token := strings.TrimPrefix(r.Header.Get(client.HeaderAuthorization), "Bearer ")
	s.sources = append(s.sources, r.Header.Get(client.HeaderTokenSource))
	account, ok := s.accounts[token]
	switch {
	case !ok:
		refuse(http.StatusUnauthorized, "identity_not_resolved")
	case s.disabled[token]:
		refuse(http.StatusForbidden, "account_disabled")
	default:
		reply(http.StatusOK, map[string]any{"data": account})
	}
}

func newAccountCLI(t *testing.T) (*testCLI, *accountServer) {
	t.Helper()
	c := newTestCLI(t)
	s := &accountServer{
		accounts: map[string]client.Identity{
			"jbt_alice": {Account: "alice", Kind: "human", Boards: []string{"GJ", "XY"}, TokenID: 1},
			"jbt_old":   {Account: "claude@old", Kind: "agent", Boards: []string{"GJ"}, WorktreeUID: "w_old", TokenID: 2},
		},
		disabled: map[string]bool{},
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	c.connect(server.URL, "u1", "Home")
	c.write(".jobboard/config.json", `{"board":"GJ"}`)
	c.store(credstore.HumanKey("u1"), "jbt_alice")
	return c, s
}

func (c *testCLI) enrolledAsOld() {
	c.record = identity.Record{WorktreeID: "w_old", InstanceUID: "u1"}
	c.store(credstore.WorktreeKey("w_old"), "jbt_old")
}

func TestWhoAmICommand(t *testing.T) {
	c, s := newAccountCLI(t)
	home := "Home at " + c.known()[0].Address
	alice := "alice (human)\ninstance: " + home + "\nboards: GJ, XY\n"
	const unresolved = "error: identity not resolved: no token is given, no agent is recognised, and this is not an interactive terminal\n"
	c.want([]string{"whoami"}, 8, "", unresolved)
	c.want([]string{"whoami", "--token", "jbt_alice"}, 0, alice, "")
	c.env[identity.TokenEnv] = "jbt_alice"
	c.want([]string{"whoami"}, 0, alice, "")
	delete(c.env, identity.TokenEnv)
	c.terminal = true
	c.want([]string{"whoami"}, 0, alice, "")
	if got := strings.Join(s.sources, " "); got != "flag env store" {
		t.Errorf("token sources = %q", got)
	}
	c.enrolledAsOld()
	c.want([]string{"whoami"}, 0, "claude@old (agent)\ninstance: "+home+"\nboards: GJ\nworktree: w_old\n", "")
	c.want([]string{"whoami", "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"account":"claude@old","kind":"agent","boards":["GJ"],"worktree_uid":"w_old","token_id":2,"instance":"Home","address":"`+c.known()[0].Address+`"}}`+"\n", "")
}

func TestAgentEnrollsOnFirstUse(t *testing.T) {
	c, s := newAccountCLI(t)
	c.terminal = true
	c.env["CLAUDECODE"] = "1"
	c.env[identity.AgentEnv] = "claude-reviewer"
	const missing = "error: not enrolled: this machine has no enrollment credential for board GJ; a human must create one\n"
	c.want([]string{"whoami"}, 7, "", missing)
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_bad")
	c.want([]string{"whoami"}, 7, "", "error: not_enrolled\n")
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_good")
	for range 2 {
		c.want([]string{"whoami"}, 0, "claude@new (agent)\ninstance: Home at "+c.known()[0].Address+"\nboards: GJ\nworktree: w_new\n", "")
	}
	want := client.Enrollment{Credential: "jbe_good", AgentName: "claude-reviewer", ProductKey: "claude", WorktreeFolder: filepath.Base(c.dir)}
	if len(s.enrolled) != 1 || s.enrolled[0] != want {
		t.Errorf("enrollments = %+v, want one %+v", s.enrolled, want)
	}
	if c.record != (identity.Record{WorktreeID: "w_new", InstanceUID: "u1"}) {
		t.Errorf("saved %+v", c.record)
	}
}

func TestEnrollCommand(t *testing.T) {
	c, s := newAccountCLI(t)
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_good")
	const text = "This worktree is enrolled as claude@new\nas claude@new\n"
	c.env[identity.TokenEnv] = "jbt_alice"
	c.want([]string{"enroll"}, 0, text, "")
	c.want([]string{"enroll"}, 0, text, "")
	c.want([]string{"enroll", "--json"}, 0,
		`{"contract":"1","ok":true,"acted_as":"claude@new","data":{"account":"claude@new","worktree_uid":"w_new"}}`+"\n", "")
	if len(s.enrolled) != 1 {
		t.Errorf("enrolled %d times, want once", len(s.enrolled))
	}
}

func TestAnEmptyBoardEnrollsNoAgent(t *testing.T) {
	c, s := newAccountCLI(t)
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_good")
	c.env[identity.AgentEnv] = "robot"
	for _, command := range []string{"enroll", "whoami", "next"} {
		for _, empty := range []string{"", "  "} {
			c.want([]string{command, "--board", empty}, 13, "", "error: the board key must not be empty\n")
		}
	}
	if len(s.enrolled) != 0 || len(s.sources) != 0 {
		t.Errorf("enrolled %+v, requests with tokens from %q", s.enrolled, s.sources)
	}
}

func TestDisabledAgentEnrollsAgainOnce(t *testing.T) {
	c, s := newAccountCLI(t)
	c.enrolledAsOld()
	s.disabled["jbt_old"] = true
	c.want([]string{"whoami"}, 19, "", "error: account_disabled\n")
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_good")
	c.want([]string{"whoami"}, 0, "claude@new (agent)\ninstance: Home at "+c.known()[0].Address+"\nboards: GJ\nworktree: w_new\n", "")
	if _, err := c.creds.Get(credstore.Service, credstore.WorktreeKey("w_old")); err == nil {
		t.Error("the token of the disabled account is still stored")
	}
	s.disabled["jbt_new"] = true
	if code, _, _ := c.run("whoami"); code != 19 || len(s.enrolled) != 2 {
		t.Errorf("still disabled after enrolling again: exit %d after %d enrollments, want 19 after 2", code, len(s.enrolled))
	}
}

func TestExplicitTokenIsNeverReplaced(t *testing.T) {
	c, s := newAccountCLI(t)
	c.enrolledAsOld()
	c.store(credstore.EnrollKey("u1", "GJ"), "jbe_good")
	s.disabled["jbt_alice"] = true
	c.want([]string{"whoami", "--token", "jbt_alice"}, 19, "", "error: account_disabled\n")
	c.env[identity.TokenEnv] = "jbt_alice"
	c.want([]string{"whoami"}, 19, "", "error: account_disabled\n")
	if len(s.enrolled) != 0 {
		t.Errorf("enrolled %+v", s.enrolled)
	}
}

func TestEnvironmentNamesFollowTheSystem(t *testing.T) {
	entries := []string{"=C:=C:\\", "jobboard_agent=Robot", "novalue"}
	for goos, name := range map[string]string{"windows": identity.AgentEnv, "linux": "jobboard_agent", "darwin": "jobboard_agent"} {
		if env := environmentOf(goos, entries); len(env) != 1 || env[name] != "Robot" {
			t.Errorf("%s: %v, want only %s", goos, env, name)
		}
	}
}

func TestEnvironment(t *testing.T) {
	t.Setenv("JOBBOARD_TEST", "a=b")
	if got := environment()["JOBBOARD_TEST"]; got != "a=b" {
		t.Errorf("JOBBOARD_TEST = %q", got)
	}
}
