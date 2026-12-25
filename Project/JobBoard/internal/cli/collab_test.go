package cli

import (
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func TestInferLinkKind(t *testing.T) {
	for value, want := range map[string]string{
		"https://github.com/DevlynZion/Giraffe.JobBoard/pull/12": "pr",
		"  https://github.com/o/r/pull/1 ":                       "pr",
		"https://github.com/o/r/pull/12/files":                   "url",
		"https://github.com/o/r/pull/12#discussion_r1":           "url",
		"https://github.com/o/r/pull/0":                          "url",
		"http://github.com/o/r/pull/12":                          "url",
		"https://example.com/o/r/pull/12":                        "url",
		"https://github.com/o/r/issues/12":                       "url",
		"HTTPS://Example.com":                                    "url",
		"http://localhost:8080/x":                                "url",
		"feat/75-cli":                                            "branch",
		"main":                                                   "branch",
		"https":                                                  "branch",
		"httpserver/fix":                                         "branch",
		"github.com/o/r/pull/12":                                 "branch",
	} {
		if got := inferLinkKind(value); got != want {
			t.Errorf("inferLinkKind(%q) = %q, want %q", value, got, want)
		}
	}
}

func commentAnswer(id, revision string) string {
	return acted(`{"id":` + id + `,"ticket":"GJ-42","author":"claude@old","body":"x","revision":` + revision + `}`)
}

func TestCommentTakesItsTextFromOneSource(t *testing.T) {
	c, s := newWorkCLI(t)
	c.write("note.md", "From *a* file\n")
	c.stdin = "From input\n"
	s.answers["POST tickets/GJ-42/comments"] = commentAnswer("12", "1")
	file := filepath.Join(c.dir, "note.md")
	const added = "Added comment 12 to GJ-42\nas claude@old\n"
	for _, tc := range []struct {
		args []string
		body string
	}{
		{[]string{"-m", "Hi\nthere"}, `Hi\nthere`},
		{[]string{"--file", file}, `From *a* file\n`},
		{[]string{"--file", "-"}, `From input\n`},
		{[]string{"-"}, `From input\n`},
	} {
		c.want(append([]string{"comment", "GJ-42"}, tc.args...), 0, added, "")
		s.want(t, `POST tickets/GJ-42/comments {"body":"`+tc.body+`","confirm_possible_secret":true}`)
	}

	const oneWay = "error: give the text of the comment in one way: -m <text>, --file <file>, or - for standard input\n"
	c.want([]string{"comment", "GJ-42"}, 13, "", oneWay)
	c.want([]string{"comment", "GJ-42", "-m", "a", "-"}, 13, "", oneWay)
	c.want([]string{"comment", "GJ-42", "-m", "a", "--file", file}, 13, "", oneWay)
	c.want([]string{"comment", "GJ-42", "Hello"}, 13, "", "error: unexpected argument \"Hello\"; give the text of the comment with -m\n")
	if code, _, stderr := c.run("comment", "GJ-42", "--file", file+".missing"); code != 13 || !strings.HasPrefix(stderr, "error: the comment cannot be read: ") {
		t.Errorf("missing file = %d, %q", code, stderr)
	}
	c.write("utf16.md", "\xff\xfeH\x00i\x00")
	if code, _, stderr := c.run("comment", "GJ-42", "--file", filepath.Join(c.dir, "utf16.md")); code != 13 || !strings.Contains(stderr, "must be valid UTF-8") {
		t.Errorf("UTF-16 file = %d, %q", code, stderr)
	}
	s.want(t)
}

func TestAnEmptyFileNameIsRefusedBeforeAnythingIsSent(t *testing.T) {
	c, s := newWorkCLI(t)
	c.stdin = "From input\n"
	for _, tc := range []struct {
		field string
		args  []string
	}{
		{"description", []string{"ticket", "create", "--title", "x", "--description-file"}},
		{"description", []string{"ticket", "edit", "GJ-5", "--description-file"}},
		{"description", []string{"epic", "create", "--title", "x", "--description-file"}},
		{"description", []string{"epic", "edit", "GJ-E3", "--description-file"}},
		{"comment", []string{"comment", "GJ-42", "--file"}},
		{"comment", []string{"comment", "edit", "12", "--revision", "2", "--file"}},
	} {
		for _, name := range []string{"", "  "} {
			c.want(append(slices.Clone(tc.args), name), 13, "", "error: the "+tc.field+" cannot be read: no file name given\n")
		}
	}
	s.want(t)
}

type countedInput struct {
	source io.Reader
	read   int
}

func (r *countedInput) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	r.read += n
	return n, err
}

func TestAnOversizedCommentIsNotReadToTheEnd(t *testing.T) {
	const limit = validate.MaxCommentBytes
	for _, tc := range []struct {
		name, text string
		exit       int
	}{
		{"at the limit", strings.Repeat("a", limit), 0},
		{"one byte over", strings.Repeat("a", limit+1), 14},
		{"far over", strings.Repeat("a", 4*limit), 14},
		{"cut inside a character", strings.Repeat("a", limit) + strings.Repeat("é", limit), 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newWorkCLI(t)
			s.answers["POST tickets/GJ-42/comments"] = commentAnswer("12", "1")
			c.write("note.md", tc.text)
			c.stdin = tc.text
			stdout, stderr := "Added comment 12 to GJ-42\nas claude@old\n", ""
			if tc.exit != 0 {
				stdout, stderr = "", "error: too large: field comment; must be at most 65536 bytes\n"
			}
			c.want([]string{"comment", "GJ-42", "--file", filepath.Join(c.dir, "note.md")}, tc.exit, stdout, stderr)
			c.want([]string{"comment", "GJ-42", "-"}, tc.exit, stdout, stderr)
			input := &countedInput{source: strings.NewReader(tc.text)}
			if _, err := readUpTo(limit+1, input, standardInput); err != nil || input.read > limit+1 {
				t.Errorf("read %d bytes, %v", input.read, err)
			}
		})
	}
}

func TestCommentEditAndRemove(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["PATCH comments/12"] = commentAnswer("12", "3")
	c.want([]string{"comment", "edit", "12", "--revision", "2", "-m", "Better"}, 0,
		"Edited comment 12 of GJ-42; it is at revision 3\nas claude@old\n", "")
	s.want(t, `PATCH comments/12 {"revision":2,"body":"Better","confirm_possible_secret":true}`)
	c.stdin = "Better"
	c.run("comment", "edit", "12", "-")
	s.want(t, `PATCH comments/12 {"revision":0,"body":"Better","confirm_possible_secret":true}`)

	s.answers["PATCH comments/12"] = refusal("conflict", `"field":"revision","revision":3`)
	code, stdout, _ := c.run("comment", "edit", "12", "-m", "Better", "--json")
	if code != 5 || !strings.HasPrefix(stdout, `{"contract":"1","ok":false,"error":{"code":"conflict","message":"conflict","details":{"field":"revision","revision":3,`) {
		t.Errorf("stale edit = %d, %q", code, stdout)
	}

	s.answers["DELETE comments/12"] = commentAnswer("12", "4")
	s.seen = nil
	c.want([]string{"comment", "remove", "12"}, 0, "Removed comment 12 from GJ-42\nas claude@old\n", "")
	s.want(t, "DELETE comments/12")
}

func TestSubtaskCommands(t *testing.T) {
	c, s := newWorkCLI(t)
	const subtask = `{"id":7,"text":"Write \u001b[2Jtests","done":false,"position":"V"}`
	s.answers["POST tickets/GJ-42/subtasks"] = acted(subtask)
	s.answers["PATCH subtasks/7"] = acted(subtask)
	s.answers["DELETE subtasks/7"] = acted(subtask)
	c.want([]string{"subtask", "add", "GJ-42", "Write tests"}, 0, "Added subtask 7 to GJ-42\nas claude@old\n", "")
	c.want([]string{"subtask", "check", "7"}, 0, "Checked subtask 7\nas claude@old\n", "")
	c.want([]string{"subtask", "uncheck", "7"}, 0, "Unchecked subtask 7\nas claude@old\n", "")
	c.want([]string{"subtask", "remove", "7"}, 0, "Removed subtask 7\nas claude@old\n", "")
	s.want(t, `POST tickets/GJ-42/subtasks {"text":"Write tests","confirm_possible_secret":true}`,
		`PATCH subtasks/7 {"done":true}`, `PATCH subtasks/7 {"done":false}`, "DELETE subtasks/7")
	c.want([]string{"subtask", "check", "7", "--json"}, 0, `{"contract":"1","ok":true,"acted_as":"claude@old","data":`+subtask+"}\n", "")
}

func TestLabelCommands(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST tickets/gj-42/labels"] = acted(`{"id":"GJ-42","labels":["area/cli"]}`)
	s.answers["DELETE tickets/GJ-42/labels/area%2Fcli"] = acted(`{"id":"GJ-42","labels":[]}`)
	c.want([]string{"label", "add", "gj-42", "area/cli"}, 0, "Added label \"area/cli\" to GJ-42\nas claude@old\n", "")
	c.want([]string{"label", "remove", "GJ-42", "area/cli"}, 0, "Removed label \"area/cli\" from GJ-42\nas claude@old\n", "")
	s.want(t, `POST tickets/gj-42/labels {"name":"area/cli","confirm_possible_secret":true}`, "DELETE tickets/GJ-42/labels/area%2Fcli")
}

func TestLinkCommands(t *testing.T) {
	c, s := newWorkCLI(t)
	const pull = "https://github.com/o/r/pull/12"
	const link = `{"id":5,"kind":"pr","value":"` + pull + `","pull_request":{"owner":"o","repo":"r","number":12}}`
	s.answers["POST tickets/GJ-42/links"] = acted(link)
	s.answers["DELETE links/5"] = acted(link)
	c.want([]string{"link", "add", "GJ-42", pull}, 0, "Added pr link 5 to GJ-42\nas claude@old\n", "")
	c.want([]string{"link", "add", "GJ-42", pull, "--json"}, 0, `{"contract":"1","ok":true,"acted_as":"claude@old","data":`+link+"}\n", "")
	s.seen = nil
	c.run("link", "add", "GJ-42", "feat/login")
	c.run("link", "add", "GJ-42", "https://example.com/7", "--kind", "issue")
	c.want([]string{"link", "remove", "5"}, 0, "Removed pr link 5\nas claude@old\n", "")
	s.want(t, `POST tickets/GJ-42/links {"kind":"branch","value":"feat/login","confirm_possible_secret":true}`,
		`POST tickets/GJ-42/links {"kind":"issue","value":"https://example.com/7","confirm_possible_secret":true}`, "DELETE links/5")
}

func TestDepCommands(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST tickets/GJ-42/dependencies"] = acted(`{"id":"GJ-42","blocked":true}`)
	s.answers["DELETE tickets/GJ-42/dependencies/GJ-7"] = acted(`{"id":"GJ-42"}`)
	c.want([]string{"dep", "add", "GJ-42", "--blocked-by", "GJ-7"}, 0, "Added GJ-7 as a blocker of GJ-42\nas claude@old\n", "")
	c.want([]string{"dep", "remove", "GJ-42", "--blocked-by", "GJ-7"}, 0, "Removed GJ-7 as a blocker of GJ-42\nas claude@old\n", "")
	s.want(t, `POST tickets/GJ-42/dependencies {"blocker":"GJ-7"}`, "DELETE tickets/GJ-42/dependencies/GJ-7")
	c.want([]string{"dep", "add", "GJ-42"}, 1, "", "error: required flag(s) \"blocked-by\" not set\n")
}

func TestCollaborationRefusals(t *testing.T) {
	c, s := newWorkCLI(t)
	for _, tc := range []struct {
		route, code string
		exit        int
		args        []string
	}{
		{"POST tickets/GJ-1/comments", "too_large", 14, []string{"comment", "GJ-1", "-m", "x"}},
		{"PATCH comments/1", "forbidden", 12, []string{"comment", "edit", "1", "--revision", "1", "-m", "x"}},
		{"DELETE comments/1", "conflict", 5, []string{"comment", "remove", "1"}},
		{"POST tickets/GJ-1/subtasks", "forbidden", 12, []string{"subtask", "add", "GJ-1", "x"}},
		{"DELETE subtasks/1", "not_found", 2, []string{"subtask", "remove", "1"}},
		{"DELETE tickets/GJ-1/labels/ui", "not_found", 2, []string{"label", "remove", "GJ-1", "ui"}},
		{"POST tickets/GJ-1/links", "invalid_input", 13, []string{"link", "add", "GJ-1", "a b"}},
		{"POST tickets/GJ-1/dependencies", "conflict", 5, []string{"dep", "add", "GJ-1", "--blocked-by", "GJ-1"}},
	} {
		s.answers[tc.route] = refusal(tc.code, "")
		c.want(tc.args, tc.exit, "", "error: "+tc.code+"\n")
	}
	s.seen = nil
	for _, args := range [][]string{{"comment", "remove"}, {"subtask", "check"}, {"link", "remove"}} {
		for _, id := range []string{"0", "x7", "GJ-1"} {
			kind := args[0]
			c.want(append(args[:2:2], id), 13, "", "error: a "+kind+` ID is a positive whole number, not "`+id+"\"\n")
		}
	}
	s.want(t)
}

func TestAPossibleSecretIsSavedWithAWarning(t *testing.T) {
	c, s := newWorkCLI(t)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	s.answers["POST tickets/GJ-42/comments"] = commentAnswer("12", "1")
	s.answers["PATCH comments/12"] = commentAnswer("12", "2")
	s.answers["POST tickets/GJ-42/subtasks"] = acted(`{"id":7}`)
	s.answers["POST tickets/GJ-42/links"] = acted(`{"id":5}`)
	s.answers["POST tickets/GJ-42/labels"] = acted(`{"id":"GJ-42"}`)
	for _, tc := range []struct {
		field string
		args  []string
	}{
		{"comment", []string{"comment", "GJ-42", "-m", secret}},
		{"comment", []string{"comment", "edit", "12", "--revision", "1", "-m", secret}},
		{"subtask", []string{"subtask", "add", "GJ-42", secret}},
		{"link", []string{"link", "add", "GJ-42", "https://example.com/?t=" + secret}},
		{"label", []string{"label", "add", "GJ-42", secret}},
	} {
		code, _, stderr := c.run(append(tc.args, "--quiet")...)
		if want := "warning: the " + tc.field + " looks like it contains a credential (github_token); if it is real, revoke it and take it out of the ticket\n"; code != 0 || stderr != want {
			t.Errorf("%v = %d, %q, want %q", tc.args[:2], code, stderr, want)
		}
	}
}

func TestCollaborationOnlyWarnsAtRisk(t *testing.T) {
	c, s := newWorkCLI(t)
	c.markAtRisk("s1", "w_old", c.now.Add(-16*time.Minute))
	s.answers["POST tickets/GJ-42/comments"] = commentAnswer("12", "1")
	c.want([]string{"comment", "GJ-42", "-m", "Saved"}, 0, "Added comment 12 to GJ-42\nas claude@old\n", "warning: "+atRiskText+"\n")
}
