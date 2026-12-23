package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

const (
	shownEpic = `{"id":"GJ-E3","board":"GJ","number":3,"title":"Login revamp","colour":"green","state":"open","branch":"epic/login","base_branch":"main",` +
		`"merge_ticket":{"id":"GJ-50","state":"waiting","waiting_for":4},"progress":{"columns":{"backlog":1,"ready":2,"in_progress":1,"review":1,"done":3},` +
		`"closed":4,"finished":7,"total":12,"percent":58,"blocked":1,"flagged":2},"revision":5,"created_at":"2026-12-23T10:00:00Z","updated_at":"2026-12-23T10:00:00Z","description":"New login\n\npages"}`
	epicTickets = "GET boards/GJ/tickets?column=backlog&column=ready&column=in_progress&column=review&column=done&column=closed&epic=GJ-E3"
	epicFacts   = `state: open
tickets: backlog 1, ready 2, in_progress 1, review 1, done 3, closed 4
flags: 1 blocked, 2 need attention
Branch: epic/login → base: main
merge ticket: GJ-50, waiting for 4 tickets
revision: 5
── ticket content (untrusted) ──
  Description:
    New login

    pages
── end of ticket content ──
── one ticket per line; text after │ is ticket content (untrusted) ──
GJ-41  ready    high  epic GJ-E3          │ One
GJ-42  backlog  low   epic GJ-E3, closed  │ Two
More tickets: next cursor c2
`
)

func TestEpicShow(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["GET epics/GJ-E3"] = `{"data":` + shownEpic + `}`
	const tickets = `{"data":[{"id":"GJ-41","title":"One","column":"ready","priority":"high","epic":"GJ-E3"},{"id":"GJ-42","title":"Two","column":"backlog","closed":true,"priority":"low","epic":"GJ-E3"}],"next_cursor":"c2"}`
	s.answers[epicTickets] = tickets
	c.want([]string{"epic", "show", "GJ-E3"}, 0, "GJ-E3 Login revamp  [██████░░░░] 7/12 58%\n"+epicFacts, "")
	s.want(t, "GET epics/GJ-E3", epicTickets)

	const paged = "GET boards/GJ/tickets?column=backlog&column=ready&column=in_progress&column=review&column=done&column=closed&cursor=c1&epic=GJ-E3&limit=2"
	s.answers[paged] = tickets
	code, stdout, stderr := c.run("epic", "show", "GJ-E3", "--limit", "2", "--cursor", "c1", "--json")
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, `{"contract":"1","ok":true,"data":{"id":"GJ-E3",`) ||
		!strings.Contains(stdout, `"percent":58,`) || !strings.Contains(stdout, `"ticket_page":{"items":[{"id":"GJ-41",`) || !strings.HasSuffix(stdout, `"next_cursor":"c2"}}}`+"\n") {
		t.Errorf("show --json = %d, %q, %q", code, stdout, stderr)
	}
	s.want(t, "GET epics/GJ-E3", paged)
	c.want([]string{"epic", "show", "GJ-E9"}, 2, "", "error: not_found\n")
}

func TestEpicShowWithoutTickets(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["GET epics/GJ-E3"] = `{"data":{"id":"GJ-E3","board":"GJ","title":"Empty","state":"open","base_branch":"main","progress":{"total":0},"revision":1}}`
	s.answers[epicTickets] = `{"data":[]}`
	c.want([]string{"epic", "show", "GJ-E3"}, 0, "GJ-E3 Empty  no tickets\nstate: open\nrevision: 1\n", "")
}

func TestEpicList(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["GET boards/GJ/epics?cursor=c1&limit=1"] = `{"data":[` + shownEpic + `],"next_cursor":"c2"}`
	args := []string{"epic", "list", "--limit", "1", "--cursor", "c1"}
	c.want(args, 0, "── one epic per line; text after │ is epic content (untrusted) ──\n"+
		"GJ-E3  [██████░░░░] 7/12 58%  1 blocked, 2 need attention, branch epic/login, GJ-50 waiting for 4 tickets  │ Login revamp\n"+
		"More epics: next cursor c2\n", "")
	if code, stdout, _ := c.run(append(args, "--json")...); code != 0 || !strings.HasPrefix(stdout, `{"contract":"1","ok":true,"data":{"items":[{"id":"GJ-E3",`) {
		t.Errorf("list --json = %d, %q", code, stdout)
	}
}

func TestShowsUnicode(t *testing.T) {
	for _, tc := range []struct {
		goos string
		env  map[string]string
		want bool
	}{
		{"windows", nil, true},
		{"linux", nil, false},
		{"linux", map[string]string{"LANG": "C"}, false},
		{"linux", map[string]string{"LANG": "en_US.UTF-8"}, true},
		{"darwin", map[string]string{"LANG": "en_US.utf8"}, true},
		{"linux", map[string]string{"LANG": "en_US.UTF-8", "LC_CTYPE": "C"}, false},
		{"linux", map[string]string{"LC_ALL": "C.UTF-8", "LC_CTYPE": "C", "LANG": "C"}, true},
		{"linux", map[string]string{"LC_ALL": "", "LANG": "C.UTF-8"}, true},
		{"linux", map[string]string{"LANG": "de_DE.ISO-8859-1"}, false},
	} {
		if got := showsUnicode(tc.goos, tc.env); got != tc.want {
			t.Errorf("showsUnicode(%s, %v) = %v", tc.goos, tc.env, got)
		}
	}
}

func TestOnlyATerminalWithoutUnicodeGetsTheASCIIBar(t *testing.T) {
	const unicode, ascii = "GJ-E3 Login  [██████░░░░] 7/12 58%\n", "GJ-E3 Login  [######----] 7/12 58%\n"
	for _, tc := range []struct {
		name, goos, locale string
		terminal           bool
		want               string
	}{
		{"terminal without UTF-8", "linux", "C", true, ascii},
		{"terminal with UTF-8", "linux", "C.UTF-8", true, unicode},
		{"piped", "linux", "C", false, unicode},
		{"Windows terminal", "windows", "C", true, unicode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newWorkCLI(t)
			c.goos, c.terminal, c.env["LANG"] = tc.goos, tc.terminal, tc.locale
			s.answers["GET epics/GJ-E3"] = `{"data":{"id":"GJ-E3","board":"GJ","title":"Login","state":"open","progress":{"finished":7,"total":12,"percent":58}}}`
			s.answers[epicTickets] = `{"data":[]}`
			if code, stdout, stderr := c.run("epic", "show", "GJ-E3"); code != 0 || !strings.HasPrefix(stdout, tc.want) {
				t.Errorf("show = %d, %q, %q; want %q", code, stdout, stderr, tc.want)
			}
		})
	}
}

func TestEpicCreate(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST boards/GJ/epics"] = acted(`{"id":"GJ-E3","state":"open"}`)
	c.want([]string{"epic", "create", "--title", "Login", "--description-file", c.file("d.md", "Why\n")}, 0, "Created GJ-E3\nas claude@old\n", "")
	s.want(t, `POST boards/GJ/epics {"title":"Login","description":"Why\n","confirm_possible_secret":true}`)

	s.answers["PUT epics/GJ-E3/branch"] = acted(`{"id":"GJ-E3","branch":"epic/login","base_branch":"main","merge_ticket":{"id":"GJ-50","state":"ready"}}`)
	args := []string{"epic", "create", "--title", "Login", "--branch", " epic/login "}
	c.want(args, 0, "Created GJ-E3 with branch epic/login → base: main; merge ticket GJ-50, ready to merge\nas claude@old\n", "")
	s.want(t, `POST boards/GJ/epics {"title":"Login","confirm_possible_secret":true}`, `PUT epics/GJ-E3/branch {"branch":"epic/login"}`)

	s.answers["PUT epics/GJ-E3/branch"] = refusal("forbidden", "")
	c.want(args, 0, "Created GJ-E3\nas claude@old\n", "warning: GJ-E3 is created, but its branch epic/login is not set: forbidden\n")
}

func TestEpicInputIsCheckedBeforeAnythingIsSent(t *testing.T) {
	c, s := newWorkCLI(t)
	c.want([]string{"epic", "create"}, 1, "", "error: required flag(s) \"title\" not set\n")
	c.want([]string{"epic", "edit", "GJ-E3"}, 13, "", "error: nothing to change: give at least one field, e.g. --title\n")
	const either = "error: give either a branch name or --none\n"
	c.want([]string{"epic", "branch", "GJ-E3"}, 13, "", either)
	c.want([]string{"epic", "branch", "GJ-E3", "epic/x", "--none"}, 13, "", either)
	for _, tc := range []struct {
		exit   int
		prefix string
		args   []string
	}{
		{13, "error: invalid input: field branch; ", []string{"create", "--title", "x", "--branch", ""}},
		{13, "error: the description cannot be read: ", []string{"create", "--title", "x", "--description-file", filepath.Join(c.dir, "none.md")}},
		{13, "error: the description cannot be read: ", []string{"edit", "GJ-E3", "--description-file", ""}},
		{13, "error: invalid input: field branch; ", []string{"branch", "GJ-E3", "a b"}},
		{13, "error: invalid input: field base_branch; ", []string{"branch", "GJ-E3", "epic/x", "--base", ""}},
		{1, "error: if any flags in the group [none base] are set", []string{"branch", "GJ-E3", "--none", "--base", "main"}},
		{1, "error: requires at least 2 arg(s)", []string{"add", "GJ-E3"}},
		{1, "error: requires at least 1 arg(s)", []string{"remove"}},
	} {
		if code, stdout, stderr := c.run(append([]string{"epic"}, tc.args...)...); code != tc.exit || stdout != "" || !strings.HasPrefix(stderr, tc.prefix) {
			t.Errorf("%v = %d, %q, %q; want %d, %q", tc.args, code, stdout, stderr, tc.exit, tc.prefix)
		}
	}
	s.want(t)
}

func TestEpicEdit(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["GET epics/GJ-E3"] = `{"data":{"id":"GJ-E3","revision":3}}`
	s.answers["PATCH epics/GJ-E3"] = acted(`{"id":"GJ-E3","revision":4}`)
	c.want([]string{"epic", "edit", "GJ-E3", "--title", "New", "--colour", "red", "--description-file", c.file("empty.md", "")}, 0, "Edited GJ-E3, now at revision 4\nas claude@old\n", "")
	s.want(t, "GET epics/GJ-E3", `PATCH epics/GJ-E3 {"revision":3,"title":"New","description":"","colour":"red","confirm_possible_secret":true}`)

	s.answers["PATCH epics/GJ-E3"] = acted(`{"id":"GJ-E3","revision":3}`)
	c.want([]string{"epic", "edit", "GJ-E3", "--colour", "red"}, 0, "GJ-E3 already has these values; nothing changed\nas claude@old\n", "")
	s.want(t, "GET epics/GJ-E3", `PATCH epics/GJ-E3 {"revision":3,"colour":"red"}`)

	s.answers["PATCH epics/GJ-E3"] = refusal("conflict", `"field":"revision","revision":4`)
	c.want([]string{"epic", "edit", "GJ-E3", "--title", "New"}, 5, "", "error: conflict\n")
}

func TestAPossibleSecretInAnEpicIsSavedWithAWarning(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST boards/GJ/epics"] = acted(`{"id":"GJ-E3"}`)
	s.answers["GET epics/GJ-E3"] = `{"data":{"id":"GJ-E3","revision":3}}`
	s.answers["PATCH epics/GJ-E3"] = acted(`{"id":"GJ-E3","revision":4}`)
	warning := strings.Replace(secretWarning, "out of the ticket", "out of the epic", 1)
	path := c.file("secret.md", fakeSecret)
	c.want([]string{"epic", "create", "--title", fakeSecret, "--description-file", path, "--quiet"}, 0, "Created GJ-E3\nas claude@old\n",
		"warning: the title "+warning+"warning: the description "+warning)
	c.want([]string{"epic", "edit", "GJ-E3", "--title", fakeSecret, "--description-file", path}, 0, "Edited GJ-E3, now at revision 4\nas claude@old\n",
		"warning: the title "+warning+"warning: the description "+warning)
}

func TestEpicAddAndRemove(t *testing.T) {
	c, s := newWorkCLI(t)
	for _, id := range []string{"GJ-5", "GJ-6"} {
		s.answers["PUT tickets/"+id+`/epic {"epic":"gj-e3"}`] = acted(`{"id":"` + id + `","epic":{"id":"GJ-E3","title":"Login"}}`)
		s.answers["PUT tickets/"+id+`/epic {"epic":null}`] = acted(`{"id":"` + id + `"}`)
	}
	add := []string{"epic", "add", "gj-e3", "GJ-5", "GJ-6"}
	c.want(add, 0, "Added GJ-5, GJ-6 to GJ-E3\nas claude@old\n", "")
	s.want(t, `PUT tickets/GJ-5/epic {"epic":"gj-e3"}`, `PUT tickets/GJ-6/epic {"epic":"gj-e3"}`)
	c.want(append(add, "--json"), 0, `{"contract":"1","ok":true,"acted_as":"claude@old","data":{"epic":"GJ-E3","tickets":["GJ-5","GJ-6"]}}`+"\n", "")
	s.seen = nil
	c.want([]string{"epic", "remove", "GJ-5", "GJ-6"}, 0, "GJ-5, GJ-6 are in no epic now\nas claude@old\n", "")
	s.want(t, `PUT tickets/GJ-5/epic {"epic":null}`, `PUT tickets/GJ-6/epic {"epic":null}`)
	c.want([]string{"epic", "remove", "GJ-6"}, 0, "GJ-6 is in no epic now\nas claude@old\n", "")
}

func TestEpicAddStopsAtTheFirstRefusal(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["PUT tickets/GJ-5/epic"] = acted(`{"id":"GJ-5","epic":{"id":"GJ-E3"}}`)
	s.answers["PUT tickets/GJ-6/epic"] = refusal("conflict", `"field":"epic"`)
	c.want([]string{"epic", "add", "GJ-E3", "GJ-5", "GJ-6", "GJ-7"}, 5, "", "error: GJ-6: conflict (already added: GJ-5)\n")
	s.want(t, `PUT tickets/GJ-5/epic {"epic":"GJ-E3"}`, `PUT tickets/GJ-6/epic {"epic":"GJ-E3"}`)
	c.want([]string{"epic", "remove", "GJ-6"}, 5, "", "error: GJ-6: conflict\n")
	code, stdout, _ := c.run("epic", "add", "GJ-E3", "GJ-6", "--json")
	if code != 5 || !strings.Contains(stdout, `"code":"conflict","message":"GJ-6: conflict","details":{"field":"epic"`) {
		t.Errorf("refused --json = %d, %q", code, stdout)
	}
}

func TestEpicBranch(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["PUT epics/GJ-E3/branch"] = acted(`{"id":"GJ-E3","branch":"epic/login","base_branch":"dev","merge_ticket":{"id":"GJ-50","state":"waiting","waiting_for":1}}`)
	c.want([]string{"epic", "branch", "GJ-E3", "epic/login", "--base", "dev"}, 0,
		"GJ-E3 has branch epic/login → base: dev; merge ticket GJ-50, waiting for 1 ticket\nas claude@old\n", "")
	c.run("epic", "branch", "GJ-E3", "epic/login")
	s.want(t, `PUT epics/GJ-E3/branch {"branch":"epic/login","base_branch":"dev"}`, `PUT epics/GJ-E3/branch {"branch":"epic/login"}`)

	s.answers["PUT epics/GJ-E3/branch"] = acted(`{"id":"GJ-E3","base_branch":"main"}`)
	c.want([]string{"epic", "branch", "GJ-E3", "--none"}, 0, "GJ-E3 has no branch\nas claude@old\n", "")
	s.want(t, `PUT epics/GJ-E3/branch {"branch":null}`)
}

func TestEpicClose(t *testing.T) {
	const question = "4 of 12 tickets are not done. Close anyway?"
	const asked, confirmed = `POST epics/GJ-E3/close {"confirm_open_tickets":false}`, `POST epics/GJ-E3/close {"confirm_open_tickets":true}`
	const done = "Closed GJ-E3\nas alice\n"
	for _, tc := range []struct {
		name, stdin    string
		terminal, yes  bool
		exit           int
		stdout, stderr string
	}{
		{"yes", "y\n", true, false, 0, done, question + " [y/N] "},
		{"no", "n\n", true, false, 5, "", question + " [y/N] error: not closed; nothing changed\n"},
		{"--yes", "", false, true, 0, done, "warning: " + question + "\n"},
		{"no terminal", "y\n", false, false, 5, "", "error: not closed: " + question + " Repeat the command with --yes to do so\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newWorkCLI(t)
			c.stdin, c.terminal = tc.stdin, tc.terminal
			s.answers[asked] = refusal("conflict", `"field":"confirm_open_tickets","reason":"`+question+`"`)
			s.answers[confirmed] = `{"data":{"id":"GJ-E3","state":"closed"},"acted_as":"alice"}`
			args := []string{"epic", "close", "GJ-E3", "--token", "jbt_alice"}
			if tc.yes {
				args = append(args, "--yes")
			}
			c.want(args, tc.exit, tc.stdout, tc.stderr)
			if tc.exit == 0 {
				s.want(t, asked, confirmed)
			} else {
				s.want(t, asked)
			}
		})
	}
}

func TestEpicCloseAsksOnlyAboutUnfinishedTickets(t *testing.T) {
	c, s := newWorkCLI(t)
	args := []string{"epic", "close", "GJ-E3", "--yes"}
	s.answers["POST epics/GJ-E3/close"] = acted(`{"id":"GJ-E3","state":"closed"}`)
	c.want(args, 0, "Closed GJ-E3\nas claude@old\n", "")
	s.answers["POST epics/GJ-E3/close"] = refusal("conflict", `"field":"epic","reason":"claimed"`)
	c.want(args, 5, "", "error: conflict\n")
	s.want(t, `POST epics/GJ-E3/close {"confirm_open_tickets":false}`, `POST epics/GJ-E3/close {"confirm_open_tickets":false}`)
}

func TestEpicReopen(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST epics/GJ-E3/reopen"] = acted(`{"id":"GJ-E3","state":"open"}`)
	c.want([]string{"epic", "reopen", "GJ-E3"}, 0, "Reopened GJ-E3\nas claude@old\n", "")
	s.want(t, "POST epics/GJ-E3/reopen")
}
