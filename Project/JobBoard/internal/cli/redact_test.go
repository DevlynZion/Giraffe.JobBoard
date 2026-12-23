package cli

import "testing"

func TestRedact(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = "POST redactions"
	const done = `"tombstone":"redacted by alice, reason: leak","reason":"leak","redacted_by":"alice","redacted_at":"2026-12-23T10:00:00Z","activity":[5]`
	for _, tc := range []struct {
		args               []string
		body, answer, text string
	}{
		{[]string{"17"}, `{"type":"comment","id":17,"reason":"leak"}`, `"type":"comment","id":17,"ticket":"GJ-42"`, "Redacted comment 17 of GJ-42"},
		{[]string{"230", "--activity"}, `{"type":"activity","id":230,"reason":"leak"}`, `"type":"activity","id":230`, "Redacted history entry 230"},
		{[]string{"gj-42", "--description"}, `{"type":"description","ticket":"gj-42","reason":"leak"}`, `"type":"description","ticket":"GJ-42"`, "Redacted a description of GJ-42"},
		{[]string{"gj-e3", "--description", "--version", "ab12"}, `{"type":"description","epic":"gj-e3","version":"ab12","reason":"leak"}`, `"type":"description","epic":"GJ-E3"`, "Redacted a description of GJ-E3"},
	} {
		s.answers["confirmed "+route] = `{"data":{` + tc.answer + `,` + done + `},"acted_as":"alice"}`
		c.wantConfirmed(s, append([]string{"redact", "--reason", "leak"}, tc.args...), tc.text+"\nas alice\n", s.prompt(),
			route+" "+tc.body, poll, route+" "+tc.body+" [S1]")
	}
	s.answers["confirmed "+route] = `{"data":{"type":"comment","id":17,"ticket":"GJ-42",` + done + `},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"redact", "17", "--reason", "leak", "--json"},
		`{"contract":"1","ok":true,"acted_as":"alice","data":{"type":"comment","id":17,"ticket":"GJ-42",`+done+`}}`+"\n", s.prompt(),
		route+` {"type":"comment","id":17,"reason":"leak"}`, poll, route+` {"type":"comment","id":17,"reason":"leak"} [S1]`)
}

func TestRedactChecksItsTarget(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, args := range [][]string{
		{"GJ-42"}, {"0"}, {"17", "--description"}, {"", "--description"}, {"GJ-42", "--activity"}, {"17", "--version", "ab"}, {"GJ-42", "--description", "--version", ""},
	} {
		if code, stdout, _ := c.run(append([]string{"redact", "--reason", "leak"}, args...)...); code != 13 || stdout != "" {
			t.Errorf("%v = %d, %q", args, code, stdout)
		}
	}
	c.want([]string{"redact", "17"}, 1, "", "error: required flag(s) \"reason\" not set\n")
	s.want(t)
}
