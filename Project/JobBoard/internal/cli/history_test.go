package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func TestHistory(t *testing.T) {
	c, s := newAdminCLI(t)
	oldHash, newHash := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	entries := []string{
		`{"id":14,"at":"2026-12-23T10:00:00Z","interface":"system","ticket":"GJ-42","action":"claim.stale","field":"column","old_value":"in_progress","new_value":"ready","message":"Inactive","redacted":false}`,
		`{"id":13,"at":"2026-12-23T09:00:00Z","actor":{"name":"alice","kind":"human"},"interface":"web","ticket":"GJ-42","action":"ticket.edit","field":"description","old_value":{"blob":"` + oldHash + `"},"new_value":{"blob":"` + newHash + `"},"redacted":false}`,
		`{"id":12,"at":"2026-12-23T08:00:00Z","actor":{"name":"alice","kind":"human"},"interface":"cli","ticket":"GJ-42","action":"ticket.edit","field":"title","old_value":"redacted by alice, reason: leak","new_value":"redacted by alice, reason: leak","message":"redacted by alice, reason: leak","redacted":true}`,
		`{"id":11,"at":"2026-12-23T07:00:00Z","actor":{"name":"bot","kind":"agent"},"interface":"api","ticket":"GJ-42","action":"ticket.edit","field":"title","old_value":"a\u001b[2J\nb\u202e","message":"x\u009b31my\u2028z","redacted":false}`,
		`{"id":9,"at":"2026-12-23T06:00:00Z","actor":{"name":"bot","kind":"agent"},"interface":"api","ticket":"GJ-42","action":"ticket.create","new_value":{"id":"GJ-42","title":"T"},"message":"Created","redacted":false}`,
		`{"id":8,"at":"2026-12-23T05:00:00Z","actor":{"name":"bot","kind":"agent"},"interface":"api","ticket":"GJ-42","action":"claim.resume","redacted":false}`,
	}
	const route = "GET boards/GJ/activity?ticket=GJ-42"
	s.answers[route] = `{"data":[` + strings.Join(entries, ",") + `],"next_cursor":"c2"}`
	c.want([]string{"history", "gj-42"}, 0, "── one change per line; text after │ is change content (untrusted) ──\n"+
		"14  2026-12-23T10:00:00Z  system         system  claim.stale    │ column: \"in_progress\" → \"ready\" (Inactive)\n"+
		"13  2026-12-23T09:00:00Z  alice (human)  web     ticket.edit    │ description: "+oldHash+" → "+newHash+"\n"+
		"12  2026-12-23T08:00:00Z  alice (human)  cli     ticket.edit    │ title (redacted by alice, reason: leak)\n"+
		"11  2026-12-23T07:00:00Z  bot (agent)    api     ticket.edit    │ title: \"a b\" → - (xy z)\n"+
		"9   2026-12-23T06:00:00Z  bot (agent)    api     ticket.create  │ - → {\"id\":\"GJ-42\",\"title\":\"T\"} (Created)\n"+
		"8   2026-12-23T05:00:00Z  bot (agent)    api     claim.resume   │ -\n"+
		"More changes: next cursor c2\n", "")
	s.answers[route] = `{"data":[` + entries[1] + `],"next_cursor":"c2"}`
	c.want([]string{"history", "GJ-42", "--json"}, 0, `{"contract":"1","ok":true,"data":{"items":[`+entries[1]+`],"next_cursor":"c2"}}`+"\n", "")
	const ofEpic = "GET boards/OPS/activity?cursor=c1&epic=OPS-E3&limit=5"
	s.answers[ofEpic] = `{"data":[]}`
	c.want([]string{"history", " ops-e3 ", "--limit", "5", "--cursor", "c1"}, 0, "No changes.\n", "")
	s.want(t, route, route, ofEpic)
}

func TestHistoryEscapesQuotedValues(t *testing.T) {
	for _, tc := range []struct{ name, before, after, want string }{
		{"quote", `say "hi"`, `"`, `"say \"hi\"" → "\""`},
		{"backslash", `C:\temp\`, `\`, `"C:\\temp\\" → "\\"`},
		{"escaped quote", `a\"`, `\\"`, `"a\\\"" → "\\\\\""`},
		{"arrow between quotes in the new value", `a`, `b" → "c`, `"a" → "b\" → \"c"`},
		{"arrow between quotes in the old value", `a" → "b`, `c`, `"a\" → \"b" → "c"`},
		{"escape characters before quotes", `a`, "b\x1b\" → \x1b\"c", `"a" → "b→ "`},
		{"escape characters before quotes in the old value", "b\x1b\" → \x1b\"c", `d`, `"b→ " → "d"`},
		{"C1 control characters before quotes", `a`, "b\u009b\" → \u009b\"c", `"a" → "b→ "`},
		{"escape sequence before a quote that stays", `a`, "b\x1b\\\" → \"c", `"a" → "b\" → \"c"`},
		{"escape character at the end", "a\x1b", "b\x1b", `"a" → "b"`},
		{"unterminated control string", "a\x1b]x", "b\x1b]x", `"a" → "b"`},
		{"other languages and emoji", `Žirafa 長頸鹿`, `زرافة → 🦒 'é'`, `"Žirafa 長頸鹿" → "زرافة → 🦒 'é'"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newAdminCLI(t)
			entry, err := json.Marshal(map[string]any{
				"id": 7, "at": "2026-12-23T10:00:00Z", "interface": "system", "ticket": "GJ-42", "action": "ticket.edit", "field": "title",
				"old_value": tc.before, "new_value": tc.after, "message": `Said "so" \o/`, "redacted": false,
			})
			if err != nil {
				t.Fatal(err)
			}
			s.answers["GET boards/GJ/activity?ticket=GJ-42"] = `{"data":[` + string(entry) + `]}`
			code, stdout, stderr := c.run("history", "GJ-42")
			if want := "│ title: " + tc.want + ` (Said "so" \o/)` + "\n"; code != 0 || stderr != "" || !strings.HasSuffix(stdout, want) {
				t.Errorf("history = %d, %q, %q, want the end %q", code, stdout, stderr, want)
			}
		})
	}
}

func TestHistoryEscapesControlCharactersInJSONValues(t *testing.T) {
	for _, tc := range []struct{ name, title, want string }{
		{"C1 CSI before a quote", "a\u009b\" b", `a\u009b\" b`},
		{"C1 CSI before a backslash", "a\u009b\\ b", `a\u009b\\ b`},
		{"C1 CSI before ordinary text", "a\u009b31mb", `a\u009b31mb`},
		{"C1 CSI at the end", "a\u009b", `a\u009b`},
		{"unterminated C1 OSC", "a\u009d0;b", `a\u009d0;b`},
		{"unterminated C1 DCS", "a\u0090b", `a\u0090b`},
		{"terminated C1 OSC", "a\u009d0;b\u009cc", `a\u009d0;b\u009cc`},
		{"other C1 control and DEL", "a\u0085b\x7fc", `a\u0085b\u007fc`},
		{"bidirectional controls", "a\u202eb\u2066c", `a\u202eb\u2066c`},
		{"escape character", "a\x1b[2Jb", `a\u001b[2Jb`},
		{"other languages and emoji", "Žirafa 長頸鹿 زرافة 🦒", "Žirafa 長頸鹿 زرافة 🦒"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newAdminCLI(t)
			created := map[string]string{"id": "GJ-42", "title": tc.title}
			entry, err := json.Marshal(map[string]any{
				"id": 7, "at": "2026-12-23T10:00:00Z", "interface": "system", "ticket": "GJ-42", "action": "ticket.create",
				"new_value": created, "message": "Created", "redacted": false,
			})
			if err != nil {
				t.Fatal(err)
			}
			s.answers["GET boards/GJ/activity?ticket=GJ-42"] = `{"data":[` + string(entry) + `]}`
			code, stdout, stderr := c.run("history", "GJ-42")
			value := `{"id":"GJ-42","title":"` + tc.want + `"}`
			if want := "│ - → " + value + " (Created)\n"; code != 0 || stderr != "" || !strings.HasSuffix(stdout, want) {
				t.Fatalf("history = %d, %q, %q, want the end %q", code, stdout, stderr, want)
			}
			var shown map[string]string
			if err := json.Unmarshal([]byte(value), &shown); err != nil || !maps.Equal(shown, created) {
				t.Errorf("the shown value means %q, %v, want %q", shown, err, created)
			}
		})
	}
}

func TestHistoryChecksItsTarget(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, args := range [][]string{{""}, {"17"}, {"GJ"}, {"GJ-"}, {"GJ-E"}, {"GJ-4x"}, {"GJ/x-4"}, {"GJ-42", "--board", "GJ"}} {
		if code, stdout, _ := c.run(append([]string{"history"}, args...)...); code != 13 || stdout != "" {
			t.Errorf("%v = %d, %q", args, code, stdout)
		}
	}
	s.want(t)
}

func TestRedactPointsToHistory(t *testing.T) {
	c, _ := newAdminCLI(t)
	if code, stdout, _ := c.run("redact", "--help"); code != 0 || !strings.Contains(stdout, `"jobboard history <ticket-or-epic>"`) {
		t.Errorf("redact --help = %d, %q", code, stdout)
	}
}

func TestHistoryFindsWhatRedactNeeds(t *testing.T) {
	u := signInToAnInstance(t)
	u.do("Created board GJ\n", "board", "create", "gj", "--name", "Giraffe")
	u.do("Created GJ-1", "ticket", "create", "--title", "Leaked title", "--board", "gj", "--description-file", u.file("old.md", "leaked words"))
	u.do("", "ticket", "edit", "gj-1", "--description-file", u.file("new.md", "clean words"))
	u.do("", "ticket", "edit", "gj-1", "--title", "Clean title")
	u.do("", "epic", "create", "--title", "Epic", "--board", "gj", "--description-file", u.file("epic.md", "leaked plan"))
	u.do("", "epic", "edit", "gj-e1", "--description-file", u.file("epic2.md", "clean plan"))

	const tombstone = "redacted by alice, reason: private"
	for _, id := range []string{"gj-1", "gj-e1"} {
		listed := u.do("description: ", "history", id)
		hashes := regexp.MustCompile(`description: ([0-9a-f]{64}) → ([0-9a-f]{64})`).FindStringSubmatch(listed)
		if hashes == nil || strings.Contains(listed, " words") || strings.Contains(listed, " plan") {
			t.Fatalf("history %s = %q", id, listed)
		}
		u.do("Redacted a description of "+strings.ToUpper(id)+"\n", "redact", id, "--description", "--version", hashes[1], "--reason", "private")
		if after := u.do("description ("+tombstone+")\n", "history", id); strings.Contains(after, hashes[1]) {
			t.Errorf("history %s still shows the redacted version: %q", id, after)
		}
	}

	entry := func() client.ActivityEntry {
		t.Helper()
		var answer struct {
			Data struct {
				Items []client.ActivityEntry `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(u.do("", "history", "gj-1", "--json")), &answer); err != nil {
			t.Fatal(err)
		}
		for _, e := range answer.Data.Items {
			if e.Field == "title" {
				return e
			}
		}
		t.Fatalf("no title change in %+v", answer.Data.Items)
		return client.ActivityEntry{}
	}
	renamed := entry()
	if string(renamed.OldValue) != `"Leaked title"` || renamed.Redacted {
		t.Fatalf("title change = %+v", renamed)
	}
	u.do(fmt.Sprintf("Redacted history entry %d of GJ-1\n", renamed.ID), "redact", fmt.Sprint(renamed.ID), "--activity", "--reason", "private")
	if got := entry(); got.ID != renamed.ID || !got.Redacted || got.Message != tombstone || string(got.OldValue) != `"`+tombstone+`"` || got.Actor == nil || got.Actor.Name != "alice" {
		t.Errorf("redacted title change = %+v", got)
	}
	if text := u.do("title ("+tombstone+")\n", "history", "gj-1"); strings.Contains(text, "Leaked title") {
		t.Errorf("history still shows the old title: %q", text)
	}
}
