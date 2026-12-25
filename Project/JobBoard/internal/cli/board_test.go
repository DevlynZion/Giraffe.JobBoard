package cli

import (
	"strings"
	"testing"
)

const boardGJ = `"key":"GJ","name":"Giraffe\nBoard","default_branch":"main","key_editable":true,"archived":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z"`

const archivedBoardAB = `"key":"AB","name":"Old","default_branch":"dev","key_editable":false,"archived":true,"archived_at":"2026-12-20T10:00:00Z","created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-20T10:00:00Z"`

func TestBoardList(t *testing.T) {
	const (
		boardXYZ = `"key":"XYZ","name":"Other","default_branch":"trunk","key_editable":false,"archived":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z"`
		header   = "── one board per line; text after │ is board content (untrusted) ──\n"
		active   = header + "GJ   default branch main   │ Giraffe Board\nXYZ  default branch trunk  │ Other\n"
	)
	list, archived := []string{"board", "list"}, []string{"board", "list", "--archived"}
	c, s := newAdminCLI(t)
	s.answers["GET boards"], s.answers["GET boards?archived=true"] = `{"data":[]}`, `{"data":[]}`
	for _, args := range [][]string{list, archived} {
		c.want(args, 0, "No boards.\n", "")
		c.want(append(args, "--json"), 0, `{"contract":"1","ok":true,"data":{"items":[]}}`+"\n", "")
	}
	s.want(t, "GET boards", "GET boards", "GET boards?archived=true", "GET boards?archived=true")

	s.answers["GET boards"] = `{"data":[{` + boardGJ + `},{` + boardXYZ + `}]}`
	s.answers["GET boards?archived=true"] = `{"data":[{` + archivedBoardAB + `}]}`
	c.want(list, 0, active, "")
	c.want(append(list, "--json"), 0, `{"contract":"1","ok":true,"data":{"items":[{`+boardGJ+`},{`+boardXYZ+`}]}}`+"\n", "")
	c.want(archived, 0, header+"AB  default branch dev  archived 2026-12-20T10:00:00Z  │ Old\n", "")
	c.want(append(archived, "--json"), 0, `{"contract":"1","ok":true,"data":{"items":[{`+archivedBoardAB+`}]}}`+"\n", "")
	s.want(t, "GET boards", "GET boards", "GET boards?archived=true", "GET boards?archived=true")

	const refused = "leave out --board: the list has every board you are a member of"
	c.want(append(list, "--board", "GJ"), 13, "", "error: "+refused+"\n")
	if code, stdout, _ := c.run("board", "list", "--board", "GJ", "--json"); code != 13 || !strings.Contains(stdout, `"code":"invalid_input"`) {
		t.Errorf("--board in JSON = %d, %q", code, stdout)
	}
	s.want(t)

	c.enrolledAsOld()
	c.want(list, 0, active, "")
	s.want(t, "GET boards")
}

func TestBoardShow(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["GET boards/GJ"] = `{"data":{` + boardGJ + `}}`
	s.answers["GET boards/AB"] = `{"data":{` + archivedBoardAB + `}}`
	c.want([]string{"board", "show"}, 0, "GJ Giraffe Board\ndefault branch: main\nkey: can change until the first ticket\ncreated: 2026-12-01T10:00:00Z\n", "")
	c.want([]string{"board", "show", "gj", "--json"}, 0, `{"contract":"1","ok":true,"data":{`+boardGJ+`}}`+"\n", "")
	const archived = "AB Old\ndefault branch: dev\narchived: 2026-12-20T10:00:00Z\ncreated: 2026-12-01T10:00:00Z\n"
	c.want([]string{"board", "show", " ab "}, 0, archived, "")
	c.want([]string{"board", "show", "--board", "ab"}, 0, archived, "")
	c.want([]string{"board", "show", "ab", "--board", "AB"}, 0, archived, "")
	s.want(t, "GET boards/GJ", "GET boards/GJ", "GET boards/AB", "GET boards/AB", "GET boards/AB")
	c.want([]string{"board", "show", "ab", "--board", "GJ"}, 13, "", "error: the command names board AB but --board names GJ\n")
	c.want([]string{"board", "show", ""}, 13, "", "error: the board key must not be empty\n")
	s.want(t)
}

func TestBoardChanges(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, tc := range []struct {
		args              []string
		route, body, text string
	}{
		{[]string{"create", "gj", "--name", "Giraffe"}, "POST boards", ` {"key":"GJ","name":"Giraffe"}`, "Created board GJ"},
		{[]string{"create", "GJ", "--name", "Giraffe", "--default-branch", "dev"}, "POST boards", ` {"key":"GJ","name":"Giraffe","default_branch":"dev"}`, "Created board GJ"},
		{[]string{"edit", "--name", "Giraffe", "--default-branch", "dev"}, "PATCH boards/GJ", ` {"name":"Giraffe","default_branch":"dev"}`, "Changed board GJ"},
		{[]string{"edit", "ab", "--key", "gj"}, "PATCH boards/AB", ` {"key":"GJ"}`, "Changed board AB, now GJ"},
		{[]string{"archive", "gj"}, "POST boards/GJ/archive", "", "Archived board GJ"},
		{[]string{"restore", "gj"}, "POST boards/GJ/restore", "", "Restored board GJ"},
		{[]string{"delete", "gj"}, "DELETE boards/GJ", "", "Deleted board GJ"},
	} {
		s.answers["confirmed "+tc.route] = `{"data":{` + boardGJ + `},"acted_as":"alice"}`
		c.wantConfirmed(s, append([]string{"board"}, tc.args...), tc.text+"\nas alice\n", s.prompt(), tc.route+tc.body, poll, tc.route+tc.body+" [S1]")
	}
	c.want([]string{"board", "edit"}, 13, "", "error: nothing to change: give --name, --default-branch or --key\n")
	for _, verb := range []string{"archive", "restore", "delete"} {
		if code, _, stderr := c.run("board", verb); code != 1 || !strings.Contains(stderr, "accepts 1 arg(s)") {
			t.Errorf("%s without a key = %d, %q", verb, code, stderr)
		}
	}
	s.want(t)
}
