package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

type adminServer struct {
	address string
	link    string
	polls   []string
	hang    bool
	answers map[string]string
	seen    []string
	keys    []string
}

func (s *adminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	route := r.Method + " " + strings.TrimPrefix(r.URL.RequestURI(), "/api/v1/")
	stepUp := r.Header.Get(client.HeaderStepUp)
	seen := strings.TrimSpace(route + " " + string(body))
	if stepUp != "" {
		seen += " [" + stepUp + "]"
	}
	s.seen = append(s.seen, seen)
	if key := r.Header.Get(client.HeaderIdempotencyKey); key != "" {
		s.keys = append(s.keys, key)
	}
	respond := func(status int, answer string) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}
	if route == "GET step-ups/S1" {
		if s.hang {
			<-r.Context().Done()
			return
		}
		status := s.polls[0]
		s.polls = s.polls[1:]
		if strings.HasPrefix(status, "{") {
			respond(http.StatusNotFound, status)
			return
		}
		respond(http.StatusOK, `{"data":{"id":"S1","status":"`+status+`"}}`)
		return
	}
	answer, open := s.answers[route]
	confirmed, administrative := s.answers["confirmed "+route]
	switch {
	case administrative && stepUp == "S1":
		respond(http.StatusOK, confirmed)
	case administrative:
		respond(http.StatusForbidden, refusal("step_up_required", `"step_up_id":"S1","url":"`+s.link+`"`))
	case open && strings.HasPrefix(answer, `{"error"`):
		respond(http.StatusForbidden, answer)
	case open:
		respond(http.StatusOK, answer)
	default:
		respond(http.StatusNotFound, refusal("not_found", ""))
	}
}

func (s *adminServer) want(t *testing.T, requests ...string) {
	t.Helper()
	if !slices.Equal(s.seen, requests) {
		t.Errorf("requests = %q\nwant %q", s.seen, requests)
	}
	s.seen, s.keys = nil, nil
}

func newAdminCLI(t *testing.T) (*testCLI, *adminServer) {
	t.Helper()
	c := newTestCLI(t)
	s := &adminServer{polls: []string{"approved"}, answers: map[string]string{}}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.address, s.link = server.URL, server.URL+"/step-up/S1"
	c.connect(server.URL, "u1", "Home")
	c.write(".jobboard/config.json", `{"board":"gj"}`)
	c.store(credstore.HumanKey("u1"), "jbt_alice")
	c.terminal = true
	return c, s
}

type adminRun struct {
	opened    []string
	openErr   error
	interrupt bool
}

func (r *adminRun) run(c *testCLI, args ...string) (int, string, string) {
	a, run := c.app(args...)
	ctx, cancel := context.WithCancel(context.Background())
	a.interrupts = func(context.Context) (context.Context, context.CancelFunc) { return ctx, cancel }
	a.openBrowser = func(link string) error {
		r.opened = append(r.opened, link)
		if r.interrupt {
			cancel()
		}
		return r.openErr
	}
	return run()
}

func (s *adminServer) prompt() string {
	return "Confirm in your browser: " + s.link + "\nWaiting until you approve or reject it there; Ctrl+C cancels.\n"
}

func (c *testCLI) wantConfirmed(s *adminServer, args []string, stdout, stderr string, requests ...string) {
	c.t.Helper()
	s.polls = []string{"approved"}
	r := &adminRun{}
	code, gotOut, gotErr := r.run(c, args...)
	if code != 0 || gotOut != stdout || gotErr != stderr {
		c.t.Errorf("%v = %d\nstdout %q\nstderr %q\nwant\nstdout %q\nstderr %q", args, code, gotOut, gotErr, stdout, stderr)
	}
	if !slices.Equal(r.opened, []string{s.link}) {
		c.t.Errorf("%v opened %v", args, r.opened)
	}
	s.want(c.t, requests...)
}

const (
	disableRobot  = "POST accounts/robot/disable"
	disabledRobot = `{"data":{"id":3,"name":"robot","kind":"agent","state":"disabled","created_at":"2026-12-01T10:00:00Z","disabled_at":"2026-12-23T10:00:00Z","disabled_by":"alice","disabled_reason":"gone"},"acted_as":"alice"}`
)

func TestStepUpWaitsThenRepeatsTheCall(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["confirmed "+disableRobot] = disabledRobot
	s.polls = []string{"pending", "pending", "approved"}
	r := &adminRun{}
	code, stdout, stderr := r.run(c, "account", "disable", "robot", "--reason", "gone", "--quiet")
	if code != 0 || stdout != "Disabled robot (agent)\nas alice\n" || stderr != s.prompt() {
		t.Errorf("disable = %d, %q, %q", code, stdout, stderr)
	}
	if len(s.keys) != 2 || s.keys[0] == s.keys[1] {
		t.Errorf("request keys = %v, want one per call", s.keys)
	}
	const poll = "GET step-ups/S1"
	s.want(t, disableRobot+` {"reason":"gone"}`, poll, poll, poll, disableRobot+` {"reason":"gone"} [S1]`)
}

func TestStepUpThatIsNotApprovedChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, poll string
		interrupt  bool
		exit       int
		message    string
	}{
		{"rejected", "rejected", false, 12, "nothing changed: it was rejected in the browser"},
		{"expired", "expired", false, 20, "nothing changed: the confirmation expired before it was approved; run the command again"},
		{"used elsewhere", "used", false, 20, "nothing changed: the confirmation was already used; run the command again"},
		{"unknown status", "odd", false, 1, `nothing changed: the instance answered with the unknown status "odd"`},
		{"Ctrl+C", "", true, 20, "nothing changed: cancelled before the action was confirmed"},
		{"gone", refusal("not_found", ""), false, 2, "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newAdminCLI(t)
			s.answers["confirmed "+disableRobot] = disabledRobot
			s.polls, s.hang = []string{tc.poll}, tc.interrupt
			code, stdout, stderr := (&adminRun{interrupt: tc.interrupt}).run(c, "account", "disable", "robot")
			if code != tc.exit || stdout != "" || stderr != s.prompt()+"error: "+tc.message+"\n" {
				t.Errorf("%d, %q, %q", code, stdout, stderr)
			}
			for _, request := range s.seen {
				if strings.HasSuffix(request, "[S1]") {
					t.Errorf("the action was repeated: %v", s.seen)
				}
			}
		})
	}
}

func TestStepUpInJSON(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["confirmed "+disableRobot] = disabledRobot
	c.wantConfirmed(s, []string{"account", "disable", "robot", "--json"},
		`{"contract":"1","ok":true,"acted_as":"alice","data":{"id":3,"name":"robot","kind":"agent","state":"disabled","created_at":"2026-12-01T10:00:00Z","disabled_at":"2026-12-23T10:00:00Z","disabled_by":"alice","disabled_reason":"gone"}}`+"\n",
		s.prompt(), disableRobot+" {}", "GET step-ups/S1", disableRobot+" {} [S1]")

	s.polls = []string{"rejected"}
	code, stdout, _ := (&adminRun{}).run(c, "account", "disable", "robot", "--json")
	want := `{"contract":"1","ok":false,"error":{"code":"forbidden","message":"nothing changed: it was rejected in the browser","details":{"step_up_id":"S1","url":"` + s.link + `"}}}` + "\n"
	if code != 12 || stdout != want {
		t.Errorf("rejected = %d, %q\nwant %q", code, stdout, want)
	}
}

func TestStepUpGoesOnWithoutABrowser(t *testing.T) {
	c, s := newAdminCLI(t)
	const notice = "notice: the browser was not opened; open the link yourself\n"
	s.answers["confirmed "+disableRobot] = disabledRobot
	if code, _, stderr := (&adminRun{openErr: errors.New("none")}).run(c, "account", "disable", "robot"); code != 0 || stderr != s.prompt()+notice {
		t.Errorf("no browser: %d, %q", code, stderr)
	}
	s.link, s.polls = "https://elsewhere.example/step-up/S1", []string{"approved"}
	r := &adminRun{}
	if code, _, stderr := r.run(c, "account", "disable", "robot"); code != 0 || stderr != s.prompt()+notice || len(r.opened) != 0 {
		t.Errorf("foreign link: %d, %q, opened %v", code, stderr, r.opened)
	}
}

func TestNoFlagSkipsTheStepUp(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, args := range [][]string{
		{"account", "disable", "robot"}, {"account", "enable", "robot"}, {"account", "cleanup"}, {"invite", "bob"},
		{"enrollment", "create"}, {"enrollment", "revoke", "1"}, {"token", "create", "ci"}, {"token", "revoke", "1"}, {"triage", "grant", "robot"},
		{"settings", "set", "backup_keep", "3"}, {"settings", "unset", "review_model", "--board", "GJ"}, {"catalogue", "add", "x", "--name", "X"},
		{"catalogue", "edit", "x"}, {"catalogue", "retire", "x"}, {"board", "create", "GJ", "--name", "G"}, {"board", "edit"}, {"board", "archive", "GJ"},
		{"board", "restore", "GJ"}, {"board", "delete", "GJ"}, {"clearout", "run", "--all"}, {"clearout", "undo", "1"}, {"redact", "1", "--reason", "x"},
	} {
		if code, _, stderr := c.run(append(args, "--yes")...); code != 1 || stderr != "error: unknown flag: --yes\n" {
			t.Errorf("%v --yes = %d, %q", args, code, stderr)
		}
	}
	s.want(t)
}

func TestAgentsGetForbidden(t *testing.T) {
	c, s := newAdminCLI(t)
	c.enrolledAsOld()
	for route, args := range map[string][]string{
		"GET accounts":                              {"account", "list"},
		disableRobot:                                {"account", "disable", "robot"},
		"POST accounts/robot/enable":                {"account", "enable", "robot"},
		"GET accounts/cleanup-preview":              {"account", "cleanup"},
		"POST invitations":                          {"invite", "bob"},
		"POST boards/GJ/enrollment-credentials":     {"enrollment", "create", "--save"},
		"GET boards/GJ/enrollment-credentials":      {"enrollment", "list"},
		"DELETE boards/GJ/enrollment-credentials/5": {"enrollment", "revoke", "5"},
		"POST tokens":                               {"token", "create", "ci"},
		"GET accounts/bob/tokens":                   {"token", "list", "--account", "bob"},
		"DELETE accounts/bob/tokens/7":              {"token", "revoke", "7", "--account", "bob"},
		"PUT boards/GJ/members/robot/triage":        {"triage", "grant", "robot"},
		"DELETE boards/GJ/members/robot/triage":     {"triage", "revoke", "robot"},
		"PUT settings/backup_keep":                  {"settings", "set", "backup_keep", "3"},
		"DELETE boards/GJ/settings/review_model":    {"settings", "unset", "review_model", "--board", "GJ"},
		"POST catalogue/products/x/retire":          {"catalogue", "retire", "x"},
		"POST boards":                               {"board", "create", "GJ", "--name", "G"},
		"DELETE boards/GJ":                          {"board", "delete", "GJ"},
		"POST boards/GJ/clearouts/preview":          {"clearout", "run", "--all"},
		"POST clearouts/1/undo":                     {"clearout", "undo", "1"},
		"POST redactions":                           {"redact", "1", "--reason", "x"},
		"GET security-log":                          {"security-log"},
	} {
		s.answers[route] = refusal("forbidden", "")
		r := &adminRun{}
		if code, stdout, stderr := r.run(c, args...); code != 12 || stdout != "" || stderr != "error: forbidden\n" || len(r.opened) != 0 {
			t.Errorf("%v = %d, %q, %q, opened %v", args, code, stdout, stderr, r.opened)
		}
		if len(s.seen) != 1 {
			t.Errorf("%v sent %v", args, s.seen)
		}
		s.seen = nil
	}
}

func TestAccountList(t *testing.T) {
	c, s := newAdminCLI(t)
	const alice = `{"id":1,"name":"alice","display_name":"Alice \u001b[2JSmith","kind":"human","state":"active","created_at":"2026-12-01T10:00:00Z","last_active_at":"2026-12-23T09:00:00Z"}`
	const robot = `{"id":3,"name":"claude@old","kind":"agent","state":"disabled","created_at":"2026-12-01T10:00:00Z","disabled_at":"2026-12-20T10:00:00Z","disabled_reason":"unused for 14 days"}`
	s.answers["GET accounts"] = `{"data":[` + alice + `]}`
	s.answers["GET accounts?include_disabled=true"] = `{"data":[` + alice + `,` + robot + `]}`
	const header = "── one account per line; text after │ is account content (untrusted) ──\n"
	c.want([]string{"account", "list"}, 0, header+"alice  human  active  last active 2026-12-23T09:00:00Z  │ Alice Smith\n", "")
	c.want([]string{"account", "list", "--disabled"}, 0, header+
		"alice       human  active                         last active 2026-12-23T09:00:00Z  │ Alice Smith\n"+
		"claude@old  agent  disabled 2026-12-20T10:00:00Z  never active                      │ reason: unused for 14 days\n", "")
	c.want([]string{"account", "list", "--json"}, 0, `{"contract":"1","ok":true,"data":{"items":[`+alice+`]}}`+"\n", "")

	s.answers["GET accounts?cursor=c1&include_disabled=true&limit=1"] = `{"data":[` + alice + `],"next_cursor":"c2"}`
	paged := []string{"account", "list", "--disabled", "--limit", "1", "--cursor", "c1"}
	c.want(paged, 0, header+"alice  human  active  last active 2026-12-23T09:00:00Z  │ Alice Smith\nMore accounts: next cursor c2\n", "")
	c.want(append(paged, "--json"), 0, `{"contract":"1","ok":true,"data":{"items":[`+alice+`],"next_cursor":"c2"}}`+"\n", "")
}

func TestAccountEnable(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = "POST accounts/claude@old/enable"
	s.answers["confirmed "+route] = `{"data":{"id":3,"name":"claude@old","kind":"agent","state":"active"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"account", "enable", "claude@old"}, "Enabled claude@old (agent)\nas alice\n", s.prompt(),
		route, "GET step-ups/S1", route+" [S1]")
}

func TestAccountCleanUp(t *testing.T) {
	c, s := newAdminCLI(t)
	const previewed = `{"accounts":[{"id":3,"name":"claude@old","created_at":"2026-12-01T10:00:00Z","last_active_at":"2026-12-02T10:00:00Z"},{"id":4,"name":"bot","created_at":"2026-12-01T10:00:00Z"}],"reason":"unused for 14 days","more":true}`
	const table = "2 agent accounts are unused for 14 days:\n  claude@old  last active 2026-12-02T10:00:00Z\n  bot         never active\nMore are unused; they follow after this clean-up\n"
	const preview, route = "GET accounts/cleanup-preview", `POST accounts/cleanup`
	s.answers[preview] = `{"data":` + previewed + `}`
	c.want([]string{"account", "cleanup", "--preview"}, 0, table, "")
	c.want([]string{"account", "cleanup", "--preview", "--json"}, 0, `{"contract":"1","ok":true,"data":`+previewed+`}`+"\n", "")
	s.want(t, preview, preview)

	s.answers["confirmed "+route] = `{"data":{"disabled":[{"id":3,"name":"claude@old"}],"skipped":[4],"reason":"unused for 14 days"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"account", "cleanup"}, "Disabled 1, unused for 14 days: claude@old\nSkipped, no longer unused: bot\nas alice\n",
		table+s.prompt()+"notice: more agent accounts are unused; run the command again\n",
		preview, route+` {"account_ids":[3,4]}`, "GET step-ups/S1", route+` {"account_ids":[3,4]} [S1]`)

	s.answers[preview] = `{"data":{"accounts":[],"reason":"unused for 14 days","more":false}}`
	c.want([]string{"account", "cleanup"}, 0, "No agent account is unused for 14 days; nothing to clean up\n", "")
	c.want([]string{"account", "cleanup", "--json"}, 0, `{"contract":"1","ok":true,"data":{"disabled":[],"skipped":[],"reason":"unused for 14 days"}}`+"\n", "")
	s.want(t, preview, preview)
}

func TestInvite(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = `POST invitations {"suggested_name":"bob"}`
	const invited = `{"data":{"id":2,"suggested_name":"bob","status":"pending","created_at":"2026-12-23T10:00:00Z","expires_at":"2026-12-30T10:00:00Z"%s},"acted_as":"alice"}`
	s.answers["confirmed POST invitations"] = strings.Replace(invited, "%s", `,"code":"ABCD","join_url":"http://localhost:1/join?code=ABCD"`, 1)
	c.wantConfirmed(s, []string{"invite", "bob"},
		"Invited bob, until 2026-12-30T10:00:00Z\nLink: http://localhost:1/join?code=ABCD\nCode: ABCD\nas alice\n", s.prompt(),
		route, "GET step-ups/S1", route+" [S1]")
	s.answers["confirmed POST invitations"] = strings.Replace(invited, "%s", "", 1)
	c.wantConfirmed(s, []string{"invite", "bob"}, "Invited bob, until 2026-12-30T10:00:00Z\nas alice\n",
		s.prompt()+"warning: the answer with the link and code was lost; invite again\n",
		route, "GET step-ups/S1", route+" [S1]")
}

const (
	boardEnroll = "boards/GJ/enrollment-credentials"
	activeForGJ = `"id":5,"board":"GJ","status":"active","created_at":"2026-12-23T10:00:00Z","created_by":"alice","expires_at":"2027-01-22T10:00:00Z","max_uses":3,"use_count":1`
)

func TestEnrollmentCreatePrintsOrSaves(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = "POST " + boardEnroll
	const created = "Created enrollment credential 5 for board GJ, for 3 uses until 2027-01-22T10:00:00Z\n"
	saved := func() string {
		secret, _ := c.creds.Get(credstore.Service, credstore.EnrollKey("u1", "GJ"))
		return secret
	}
	s.answers["confirmed "+route] = `{"data":{` + activeForGJ + `,"credential":"jbe_secret"},"acted_as":"alice"}`
	const limited = route + ` {"lifetime_seconds":2592000,"max_uses":3}`
	c.wantConfirmed(s, []string{"enrollment", "create", "--lifetime", "30d", "--max-uses", "3"}, created+"Credential: jbe_secret\nas alice\n", s.prompt(),
		limited, "GET step-ups/S1", limited+" [S1]")
	if saved() != "" {
		t.Error("stored without --save")
	}
	if err := c.creds.Set(credstore.Service, credstore.EnrollKey("u1", "GJ"), "jbe_old"); err != nil {
		t.Fatal(err)
	}
	c.wantConfirmed(s, []string{"enrollment", "create", "--save"}, created+"Saved for the agents on this machine\nas alice\n",
		s.prompt()+"notice: the credential stored before for board GJ was replaced but may still work; find it with \"jobboard enrollment list --board GJ\" and revoke it if nobody needs it\n",
		route+" {}", "GET step-ups/S1", route+" {} [S1]")
	if saved() != "jbe_secret" {
		t.Errorf("stored %q", saved())
	}
	c.wantConfirmed(s, []string{"enrollment", "create", "--save", "--json"},
		`{"contract":"1","ok":true,"acted_as":"alice","data":{`+activeForGJ+`,"saved":true}}`+"\n", s.prompt(),
		route+" {}", "GET step-ups/S1", route+" {} [S1]")

	s.answers["confirmed "+route] = `{"data":{` + activeForGJ + `},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"enrollment", "create"}, created+"as alice\n",
		s.prompt()+"warning: the answer with the credential was lost; revoke credential 5 and create another\n",
		route+" {}", "GET step-ups/S1", route+" {} [S1]")
}

func TestEnrollmentCreateThatCannotBeStoredNamesTheCredential(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["confirmed POST "+boardEnroll] = `{"data":{` + activeForGJ + `,"credential":"jbe_secret"},"acted_as":"alice"}`
	a, run := c.app("enrollment", "create", "--save")
	a.openBrowser = func(string) error { return nil }
	a.openCreds = func() (credstore.Store, error) { return fullCreds{c.creds}, nil }
	code, stdout, stderr := run()
	want := s.prompt() + "error: enrollment credential 5 was created but cannot be stored; revoke it with \"jobboard enrollment revoke 5 --board GJ\": full\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Errorf("%d, %q, %q\nwant %q", code, stdout, stderr, want)
	}
}

func TestEnrollmentListAndRevoke(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["GET "+boardEnroll] = `{"data":[{` + activeForGJ + `},{"id":12,"board":"GJ","status":"revoked","created_at":"2026-12-01T10:00:00Z","expires_at":"2027-01-01T10:00:00Z","max_uses":50,"use_count":0}]}`
	c.want([]string{"enrollment", "list"}, 0,
		"5   active   1 of 3 uses   expires 2027-01-22T10:00:00Z  created by alice\n"+
			"12  revoked  0 of 50 uses  expires 2027-01-01T10:00:00Z  created by -\n", "")
	s.answers["GET boards/AB/enrollment-credentials"] = `{"data":[]}`
	c.want([]string{"enrollment", "list", "--board", " ab "}, 0, "No enrollment credentials.\n", "")
	c.want([]string{"enrollment", "list", "--board", "AB", "--json"}, 0, `{"contract":"1","ok":true,"data":{"items":[]}}`+"\n", "")
	s.seen = nil

	const route = "DELETE " + boardEnroll + "/5"
	s.answers["confirmed "+route] = `{"data":{` + activeForGJ + `},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"enrollment", "revoke", "5"}, "Revoked enrollment credential 5 of board GJ\nas alice\n", s.prompt(),
		route, "GET step-ups/S1", route+" [S1]")
}

func TestTokenList(t *testing.T) {
	c, s := newAdminCLI(t)
	const listed = `{"data":[{"id":7,"label":"ci\nbox","hint":"ab12","created_at":"2026-12-01T10:00:00Z","last_used_at":"2026-12-23T09:00:00Z","expires_at":"2027-01-01T10:00:00Z"},{"id":12,"hint":"cd34","created_at":"2026-12-01T10:00:00Z"}]}`
	const text = "── one token per line; text after │ is token content (untrusted) ──\n" +
		"7   ends in ab12  created 2026-12-01T10:00:00Z  last used 2026-12-23T09:00:00Z  expires 2027-01-01T10:00:00Z  │ ci box\n" +
		"12  ends in cd34  created 2026-12-01T10:00:00Z  never used                      never expires                 │ -\n"
	s.answers["GET tokens"] = listed
	c.want([]string{"token", "list"}, 0, text, "")
	s.want(t, "GET tokens")
	const others = "GET accounts/bob/tokens"
	s.answers["confirmed "+others] = listed
	c.wantConfirmed(s, []string{"token", "list", "--account", "bob"}, text, s.prompt(), others, "GET step-ups/S1", others+" [S1]")
}

func TestTokenCreate(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["confirmed POST tokens"] = `{"data":{"id":8,"label":"ci","hint":"cret","created_at":"2026-12-23T10:00:00Z","expires_at":"2026-12-24T22:00:00Z","token":"jbt_secret"},"acted_as":"alice"}`
	const limited = `POST tokens {"label":"ci","expires_at":"2026-12-24T22:00:00Z"}`
	c.wantConfirmed(s, []string{"token", "create", "ci", "--lifetime", "36h"}, "Created token 8, until 2026-12-24T22:00:00Z\nToken: jbt_secret\nas alice\n", s.prompt(),
		limited, "GET step-ups/S1", limited+" [S1]")
	s.answers["confirmed POST tokens"] = `{"data":{"id":8,"label":"ci","hint":"cret","created_at":"2026-12-23T10:00:00Z"},"acted_as":"alice"}`
	const forever = `POST tokens {"label":"ci"}`
	c.wantConfirmed(s, []string{"token", "create", "ci"}, "Created token 8, which never expires\nas alice\n",
		s.prompt()+"warning: the answer with the token was lost; revoke token 8 and create another\n",
		forever, "GET step-ups/S1", forever+" [S1]")
}

func TestTokenRevoke(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["DELETE tokens/7"] = `{"data":{"id":7},"acted_as":"alice"}`
	c.want([]string{"token", "revoke", "7"}, 0, "Revoked token 7\nas alice\n", "")
	s.want(t, "DELETE tokens/7")
	const others = "DELETE accounts/bob/tokens/7"
	s.answers["confirmed "+others] = `{"data":{"id":7},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"token", "revoke", "7", "--account", "bob"}, "Revoked token 7\nas alice\n", s.prompt(), others, "GET step-ups/S1", others+" [S1]")
}

func TestTriage(t *testing.T) {
	c, s := newAdminCLI(t)
	const grant, revoke = "PUT boards/GJ/members/robot/triage", "DELETE boards/AB/members/robot/triage"
	s.answers["confirmed "+grant] = `{"data":{"board":"GJ","account":"robot","triage":true},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"triage", "grant", "robot"}, "Granted triage to robot on board GJ\nas alice\n", s.prompt(), grant, "GET step-ups/S1", grant+" [S1]")
	s.answers["confirmed "+revoke] = `{"data":{"board":"AB","account":"robot","triage":false},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"triage", "revoke", "robot", "--board", "ab"}, "Revoked triage from robot on board AB\nas alice\n", s.prompt(), revoke, "GET step-ups/S1", revoke+" [S1]")
}

func TestAdministrationChecksItsInputFirst(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, args := range [][]string{
		{"enrollment", "create", "--lifetime", ""}, {"enrollment", "create", "--lifetime", "d"}, {"enrollment", "create", "--lifetime", "0d"},
		{"enrollment", "create", "--lifetime", "-1h"}, {"enrollment", "create", "--lifetime", "1.5s"}, {"enrollment", "create", "--lifetime", "36501d"},
		{"enrollment", "create", "--lifetime", "99999999999999999999d"}, {"enrollment", "create", "--max-uses", "0"},
		{"enrollment", "revoke", "x"}, {"token", "revoke", "0"}, {"token", "create", "ci", "--lifetime", "soon"},
		{"token", "list", "--account", ""}, {"token", "revoke", "7", "--account", ""},
	} {
		if code, stdout, _ := c.run(args...); code != 13 || stdout != "" {
			t.Errorf("%v = %d, %q", args, code, stdout)
		}
	}
	s.want(t)
}
