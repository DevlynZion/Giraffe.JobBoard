package cli

import "testing"

func TestSecurityLog(t *testing.T) {
	c, s := newAdminCLI(t)
	const first = `{"id":9,"at":"2026-12-23T10:00:00Z","event":"clearout","account":"alice","token_id":3,"interface":"api","source_ip":"127.0.0.1","board":"GJ","details":{"clearout":4,"note":"a\nb"}}`
	const second = `{"id":8,"at":"2026-12-23T09:00:00Z","event":"signin.fail"}`
	s.answers["GET security-log"] = `{"data":[` + first + `,` + second + `],"next_cursor":"c2"}`
	const text = "── one event per line; text after │ is event content (untrusted) ──\n" +
		"2026-12-23T10:00:00Z  clearout     alice  api, token 3, 127.0.0.1  board GJ  │ {\"clearout\":4,\"note\":\"a\\nb\"}\n" +
		"2026-12-23T09:00:00Z  signin.fail  -      -                        -         │ -\n" +
		"More events: next cursor c2\n"
	c.want([]string{"security-log"}, 0, text, "")
	c.want([]string{"security-log", "--json"}, 0, `{"contract":"1","ok":true,"data":{"items":[`+first+`,`+second+`],"next_cursor":"c2"}}`+"\n", "")
	const filtered = "GET security-log?account=bob&board=AB&cursor=c1&event=signin.ok&limit=5&since=2026-06-01T00%3A00%3A00Z"
	s.answers[filtered] = `{"data":[]}`
	c.want([]string{"security-log", "--account", "bob", "--board", "ab", "--event", "signin.ok", "--since", "2026-06-01", "--limit", "5", "--cursor", "c1"}, 0, "No events.\n", "")
	s.want(t, "GET security-log", "GET security-log", filtered)
	c.want([]string{"security-log", "--since", "yesterday"}, 13, "", "error: --since must be a date such as 2026-06-01, which means midnight UTC, or an RFC 3339 time, not \"yesterday\"\n")
}

func TestSecurityLogEscapesControlCharactersInDetails(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["GET security-log"] = "{\"data\":[{\"id\":9,\"at\":\"2026-12-23T10:00:00Z\",\"event\":\"clearout\",\"details\":{\"note\":\"a\u009b\\\" b\u202ec\u009dd\",\"clearout\":4}}]}"
	c.want([]string{"security-log"}, 0, "── one event per line; text after │ is event content (untrusted) ──\n"+
		`2026-12-23T10:00:00Z  clearout  -  -  -  │ {"note":"a\u009b\" b\u202ec\u009dd","clearout":4}`+"\n", "")
}
