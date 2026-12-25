package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
)

func (f *fixture) requestStepUp(p auth.Principal, action string, params any, description string) string {
	f.t.Helper()
	id, _, err := f.stepUps.Request(context.Background(), p, action, params, description)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) aliceWithToken() auth.Principal {
	f.t.Helper()
	issued, err := f.tokens.Issue(context.Background(), 1, "laptop", time.Time{}, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", TokenID: issued.ID}
}

const stepUpButton = "Approve with my passkey"

func TestStepUpPageShowsWhatWillHappen(t *testing.T) {
	f := newFixture(t)
	id := f.requestStepUp(f.aliceWithToken(), "board.create", map[string]any{"key": "GJ", "name": "Giraffe <b>"}, "Create board GJ \"Giraffe <b>\"")
	path := "/step-up/" + id
	wantText(t, "pending", f.get(path), http.StatusOK, []string{
		"<strong>alice</strong>", "Create board GJ &#34;Giraffe &lt;b&gt;&#34;", "<code>board.create</code>",
		"<pre>{\n  &#34;key&#34;: &#34;GJ&#34;,\n  &#34;name&#34;: &#34;Giraffe &lt;b&gt;&#34;\n}</pre>",
		"The command line or terminal UI", stepUpButton, "Reject", "data-seconds-left=\"", "Time left",
		`<form method="post" data-passkey="get" data-begin="/api/v1/webauthn/reauth/begin" data-finish="/api/v1/webauthn/reauth/finish" data-then="/api/v1/step-ups/` + id + `/approve" data-next="` + path + `">`,
		`<form method="post" data-passkey="get" data-when-needed data-begin="/api/v1/webauthn/reauth/begin" data-finish="/api/v1/webauthn/reauth/finish" data-then="/api/v1/step-ups/` + id + `/reject" data-next="` + path + `">`,
	}, []string{"The web UI", "<b>"})

	inWeb := f.requestStepUp(f.alice(), "board.create", nil, "Create a board")
	wantText(t, "requested in the web UI", f.get("/step-up/"+inWeb), http.StatusOK, []string{"The web UI", stepUpButton}, []string{"The command line"})
}

func TestStepUpPageIsOnlyForTheRequester(t *testing.T) {
	f := newFixture(t)
	bobs := f.requestStepUp(auth.Principal{AccountID: 2, Kind: auth.KindHuman, Name: "bob"}, "board.create", nil, "Create board BOB")
	for name, id := range map[string]string{"another account's": bobs, "unknown": "NOPE"} {
		wantText(t, name, f.get("/step-up/"+id), http.StatusNotFound, []string{"no such step-up"}, []string{"Create board BOB", stepUpButton})
	}
	path := "/step-up/" + bobs
	if got := f.call(http.MethodGet, path, "", nil); got.status != http.StatusSeeOther || got.header.Get("Location") != "/signin?next="+url.QueryEscape(path) {
		t.Errorf("signed out: status %d Location %q", got.status, got.header.Get("Location"))
	}
}

func TestStepUpPageAfterTheDecision(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	session := f.alice().SessionID
	gone := []string{stepUpButton, "data-passkey", "Time left"}
	request := func(p auth.Principal) string { return f.requestStepUp(p, "board.create", nil, "Create board GJ") }
	show := func(name, id string, wanted ...string) {
		t.Helper()
		wantText(t, name, f.get("/step-up/"+id), http.StatusOK, append(wanted, "Create board GJ"), gone)
	}

	id := request(f.aliceWithToken())
	if err := f.stepUps.Approve(ctx, id, session); err != nil {
		t.Fatal(err)
	}
	show("approved", id, "You approved this action", "go back to your terminal")
	f.exec(`UPDATE step_up SET status = 'used', used_at = 2 WHERE public_id = ?`, id)
	show("used", id, "it was carried out", "cannot be used again", "go back to your terminal")

	id = request(f.alice())
	if err := f.stepUps.Reject(ctx, id, session); err != nil {
		t.Fatal(err)
	}
	show("rejected", id, "You rejected this action", "go back to the page you came from")

	id = request(f.aliceWithToken())
	f.exec(`UPDATE step_up SET expires_at = 1 WHERE public_id = ?`, id)
	show("expired", id, "has expired", "go back to your terminal and ask for it again")

	id = request(f.aliceWithToken())
	f.exec(`UPDATE instance SET epoch = epoch + 1`)
	f.exec(`UPDATE web_session SET epoch = epoch + 1`)
	show("older epoch", id, "has expired")
}

func TestSecondsUntil(t *testing.T) {
	now := time.UnixMilli(1782723600000)
	for left, want := range map[time.Duration]int64{
		5 * time.Minute: 300, 1001 * time.Millisecond: 2, time.Second: 1, time.Millisecond: 1, 0: 0, -time.Hour: 0,
	} {
		if got := secondsUntil(now.Add(left), now); got != want {
			t.Errorf("%v = %d, want %d", left, got, want)
		}
	}
}

func TestReadableJSONShowsHiddenCharacters(t *testing.T) {
	for raw, want := range map[string]string{
		`{"a":1,"b":["x"]}`:    "{\n  \"a\": 1,\n  \"b\": [\n    \"x\"\n  ]\n}",
		`{}`:                   "{}",
		`null`:                 "null",
		"\"caf\u00e9 \u5b57\"": "\"caf\u00e9 \u5b57\"",
		"\"a\u202eb\u200bc\"":  `"a\u202eb\u200bc"`,
		"\"\U000e0041\"":       `"\udb40\udc41"`,
		`"line one\nline two"`: `"line one\nline two"`,
	} {
		if got, err := readableJSON(json.RawMessage(raw)); err != nil || got != want {
			t.Errorf("%q = %q (%v), want %q", raw, got, err, want)
		}
	}
	if _, err := readableJSON(json.RawMessage(`{`)); err == nil {
		t.Error("broken JSON was accepted")
	}
}

func TestStepUpDescriptionCannotReorderItsText(t *testing.T) {
	f := newFixture(t)
	id := f.requestStepUp(f.alice(), "board.delete", nil, "Delete \u202eboard GJ")
	wantText(t, "bidi override", f.get("/step-up/"+id), http.StatusOK, []string{"Delete board GJ"}, []string{"\u202e"})
}
