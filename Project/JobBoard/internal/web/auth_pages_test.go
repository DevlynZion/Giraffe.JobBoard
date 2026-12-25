package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
)

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) addPasskey(id, accountID int64, name string) {
	f.t.Helper()
	f.exec(`INSERT INTO passkey (id, account_id, credential_id, public_key, sign_count, flags, name, created_at) VALUES (?, ?, randomblob(32), x'00', 0, 5, ?, 1782723600000)`, id, accountID, name)
}

func (f *fixture) startCLISignIn(label string) clisignin.Created {
	f.t.Helper()
	created, err := f.signIns.Create(context.Background(), label, "127.0.0.1")
	if err != nil {
		f.t.Fatal(err)
	}
	return created
}

func (f *fixture) alice() auth.Principal {
	f.t.Helper()
	p := auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	if err := f.store.Task.Reader.QueryRowContext(context.Background(), `SELECT id FROM web_session WHERE account_id = 1`).Scan(&p.SessionID); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) write(method, path string, body url.Values, headers ...string) answer {
	f.t.Helper()
	return f.call(method, path, f.cookie, body, append([]string{"X-CSRF-Token", session.CSRFToken(f.cookie), "Idempotency-Key", "k", "HX-Request", "true"}, headers...)...)
}

func wantText(t *testing.T, name string, got answer, status int, wanted, unwanted []string) {
	t.Helper()
	if got.status != status {
		t.Errorf("%s: status %d, want %d; body %s", name, got.status, status, got.body)
	}
	for _, want := range wanted {
		if !strings.Contains(got.body, want) {
			t.Errorf("%s lacks %q:\n%s", name, want, got.body)
		}
	}
	for _, bad := range unwanted {
		if strings.Contains(got.body, bad) {
			t.Errorf("%s has %q:\n%s", name, bad, got.body)
		}
	}
}

func TestSignedOutPages(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		name, path       string
		wanted, unwanted []string
	}{
		{"sign-in", "/signin",
			[]string{`data-passkey="get"`, `data-begin="/api/v1/webauthn/login/begin"`, `data-finish="/api/v1/webauthn/login/finish"`, `data-next="/"`, `href="/join"`, `href="/recover"`},
			[]string{"Sign out", "csrf-token"}},
		{"invitation", "/join?code=ABC%22%3E",
			[]string{`data-passkey="create"`, `data-begin="/api/v1/join/begin"`, `data-finish="/api/v1/join/finish"`, `value="ABC&#34;&gt;"`, "Invitation code", "name suggested in the invitation"},
			[]string{"/api/v1/bootstrap", "Bootstrap code"}},
		{"bootstrap", "/join?bootstrap=1&code=XYZ",
			[]string{`data-begin="/api/v1/bootstrap/begin"`, `data-finish="/api/v1/bootstrap/finish"`, `value="XYZ"`, "Bootstrap code", `maxlength="64" required`},
			[]string{"/api/v1/join", "Invitation code"}},
		{"bootstrap without its code", "/join?bootstrap=1", []string{`name="code" value=""`, "secrets/bootstrap-code"}, nil},
		{"recovery", "/recover?code=R1",
			[]string{`data-passkey="create"`, `data-begin="/api/v1/recover/begin"`, `data-finish="/api/v1/recover/finish"`, `value="R1"`, `name="revoke_old_passkeys" checked`, `data-next="/account/passkeys"`},
			nil},
	} {
		wantText(t, c.name, f.call(http.MethodGet, c.path, "", nil), http.StatusOK, c.wanted, c.unwanted)
	}
}

func TestSignInReturnsOnlyToThisInstance(t *testing.T) {
	f := newFixture(t)
	for next, want := range map[string]string{
		"/cli-signin/ABC":       "/cli-signin/ABC",
		"/a?x=1&y=2":            "/a?x=1&y=2",
		"":                      "/",
		"account":               "/",
		"https://evil.example/": "/",
		"//evil.example/":       "/",
		`/\evil.example/`:       "/",
		"/\t/evil.example/":     "/",
		"javascript:alert(1)":   "/",
	} {
		got := f.call(http.MethodGet, "/signin?"+url.Values{"next": {next}}.Encode(), "", nil)
		m := regexp.MustCompile(`data-next="([^"]*)"`).FindStringSubmatch(got.body)
		if len(m) != 2 || html.UnescapeString(m[1]) != want {
			t.Errorf("next %q: %v, want %q", next, m, want)
		}
	}
}

func TestPasskeyPagesMoveToTheLocalhostAddress(t *testing.T) {
	f := newFixture(t)
	origin := f.passkeys.Origins[0]
	for host, want := range map[string]string{
		"127.0.0.1:7744":                      origin + "/join?code=A%26B",
		"[::1]:7744":                          origin + "/join?code=A%26B",
		"127.0.0.1":                           origin + "/join?code=A%26B",
		"board.example.com":                   "",
		"192.0.2.1:7744":                      "",
		strings.TrimPrefix(origin, "http://"): "",
	} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, f.origin+"/join?code=A%26B", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := f.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := resp.Header.Get("Location"); got != want || (want != "") != (resp.StatusCode == http.StatusSeeOther) {
			t.Errorf("host %q: status %d Location %q, want %q", host, resp.StatusCode, got, want)
		}
		wantPageHeaders(t, host, resp.Header)
	}
}

func TestPasskeysPage(t *testing.T) {
	f := newFixture(t)
	add := []string{`data-begin="/api/v1/webauthn/register/begin"`, `data-finish="/api/v1/webauthn/register/finish"`}
	wantText(t, "no passkeys", f.get("/account/passkeys"), http.StatusOK, append(add, "You have no passkey"), []string{"<table>"})

	f.addPasskey(1, 1, "Laptop <b>")
	f.addPasskey(2, 2, "Bob's phone")
	wantText(t, "one passkey", f.get("/account/passkeys"), http.StatusOK,
		append(add, `value="Laptop &lt;b&gt;"`, "2026-06-29 09:00 UTC", "Never", "This is your only passkey"), []string{"Bob", "<b>"})

	f.addPasskey(3, 1, "Phone")
	f.exec(`UPDATE passkey SET last_used_at = 1782727200000 WHERE id = 3`)
	wantText(t, "two passkeys", f.get("/account/passkeys"), http.StatusOK, []string{"Laptop", "Phone", "2026-06-29 10:00 UTC"}, []string{"only passkey"})

	if got := f.call(http.MethodGet, "/account/passkeys", "", nil); got.status != http.StatusSeeOther || got.header.Get("Location") != "/signin?next=%2Faccount%2Fpasskeys" {
		t.Errorf("signed out: status %d Location %q", got.status, got.header.Get("Location"))
	}
}

func TestRenameAndRemoveAPasskey(t *testing.T) {
	f := newFixture(t)
	f.addPasskey(1, 1, "Laptop")
	f.addPasskey(2, 1, "Phone")
	f.addPasskey(3, 2, "Bob's phone")

	renamed := f.write(http.MethodPatch, "/account/passkeys/1", url.Values{"name": {"Work laptop"}})
	wantText(t, "rename", renamed, http.StatusOK, []string{`value="Work laptop"`, "Phone"}, []string{`value="Laptop"`, "<html"})
	if !strings.HasPrefix(renamed.body, `<div id="passkeys">`) {
		t.Errorf("the answer does not replace the list: %s", renamed.body)
	}
	removed := f.write(http.MethodDelete, "/account/passkeys/2", nil)
	wantText(t, "remove", removed, http.StatusOK, []string{"Work laptop", "only passkey"}, []string{"Phone"})

	for name, c := range map[string]struct {
		method, id string
		status     int
	}{
		"rename another account's": {http.MethodPatch, "3", http.StatusNotFound},
		"remove another account's": {http.MethodDelete, "3", http.StatusNotFound},
		"rename a removed one":     {http.MethodPatch, "2", http.StatusNotFound},
		"not a number":             {http.MethodDelete, "x", http.StatusNotFound},
	} {
		wantText(t, name, f.write(c.method, "/account/passkeys/"+c.id, url.Values{"name": {"x"}}), c.status, []string{"no such passkey"}, nil)
	}
	wantText(t, "empty name", f.write(http.MethodPatch, "/account/passkeys/1", url.Values{"name": {" "}}), http.StatusBadRequest, []string{"is required"}, nil)
	wantText(t, "no CSRF token", f.call(http.MethodDelete, "/account/passkeys/1", f.cookie, nil, "Idempotency-Key", "k"), http.StatusForbidden, []string{"CSRF"}, nil)
	wantText(t, "after the refusals", f.get("/account/passkeys"), http.StatusOK, []string{"Work laptop"}, nil)
}

func TestSignOut(t *testing.T) {
	for _, htmx := range []bool{false, true} {
		f := newFixture(t, failingRoute)
		wantText(t, "home", f.get("/"), http.StatusOK, []string{`hx-post="/signout"`, `href="/account/passkeys"`}, nil)
		wantText(t, "error page", f.get("/test/fail/missing"), http.StatusNotFound, []string{`hx-post="/signout"`, session.CSRFToken(f.cookie)}, nil)
		if got := f.call(http.MethodPost, "/signout", f.cookie, nil, "Idempotency-Key", "k"); got.status != http.StatusForbidden {
			t.Errorf("no CSRF token: status %d", got.status)
		}
		headers := []string{"X-CSRF-Token", session.CSRFToken(f.cookie), "Idempotency-Key", "k"}
		status, target := http.StatusSeeOther, "Location"
		if htmx {
			headers = append(headers, "HX-Request", "true")
			status, target = http.StatusNoContent, "HX-Redirect"
		}
		got := f.call(http.MethodPost, "/signout", f.cookie, nil, headers...)
		if got.status != status || got.header.Get(target) != "/signin" || !strings.Contains(got.header.Get("Set-Cookie"), "jb_session=; Path=/;") || !strings.Contains(got.header.Get("Set-Cookie"), "Max-Age=0") {
			t.Errorf("htmx %v: status %d headers %v", htmx, got.status, got.header)
		}
		if after := f.get("/"); after.status != http.StatusSeeOther || after.header.Get("Location") != "/signin" {
			t.Errorf("htmx %v: the old cookie still works: status %d", htmx, after.status)
		}
	}
}

func TestCLISignInPage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	question := "Do the codes match?"

	created := f.startCLISignIn("laptop <i>")
	path := "/cli-signin/" + created.ID
	wantText(t, "pending", f.get(path), http.StatusOK, []string{
		question, created.UserCode, "laptop &lt;i&gt;", "<strong>alice</strong>",
		`data-begin="/api/v1/webauthn/reauth/begin"`, `data-finish="/api/v1/webauthn/reauth/finish"`,
		`data-then="/api/v1/cli-signins/` + created.ID + `/approve"`, `data-then="/api/v1/cli-signins/` + created.ID + `/reject"`, `data-next="` + path + `"`,
	}, []string{created.PollSecret})
	if got := f.call(http.MethodGet, path, "", nil); got.status != http.StatusSeeOther || got.header.Get("Location") != "/signin?next="+url.QueryEscape(path) {
		t.Errorf("signed out: status %d Location %q", got.status, got.header.Get("Location"))
	}
	if _, err := f.signIns.Approve(ctx, f.alice(), created.ID, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	wantText(t, "approved", f.get(path), http.StatusOK, []string{"is approved"}, []string{question, created.UserCode})
	if _, err := f.signIns.Collect(ctx, created.ID, created.PollSecret, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	wantText(t, "collected", f.get(path), http.StatusOK, []string{"is approved"}, []string{question})

	rejected := f.startCLISignIn("laptop")
	if _, err := f.signIns.Reject(ctx, f.alice(), rejected.ID); err != nil {
		t.Fatal(err)
	}
	wantText(t, "rejected", f.get("/cli-signin/"+rejected.ID), http.StatusOK, []string{"was rejected"}, []string{question})

	expired := f.startCLISignIn("laptop")
	f.exec(`UPDATE cli_signin SET expires_at = 1 WHERE public_id = ?`, expired.ID)
	wantText(t, "expired", f.get("/cli-signin/"+expired.ID), http.StatusOK, []string{"has expired", "Start it again"}, []string{question})

	wantText(t, "unknown", f.get("/cli-signin/NOPE"), http.StatusNotFound, []string{"no such CLI sign-in"}, []string{question})
}

func TestPasskeyFormsCallExistingEndpoints(t *testing.T) {
	f := newFixture(t)
	target := regexp.MustCompile(`data-(?:begin|finish|then)="([^"]+)"`)
	seen := map[string]bool{}
	for _, path := range []string{"/signin", "/join", "/join?bootstrap=1", "/recover", "/account/passkeys", "/cli-signin/" + f.startCLISignIn("laptop").ID, "/step-up/" + f.requestStepUp(f.alice(), "a", nil, "d")} {
		for _, m := range target.FindAllStringSubmatch(f.get(path).body, -1) {
			seen[m[1]] = true
		}
	}
	if len(seen) != 16 {
		t.Errorf("%d endpoints: %v", len(seen), seen)
	}
	for path := range seen {
		if got := f.call(http.MethodPost, path, "", nil); got.status == http.StatusNotFound || got.status == http.StatusMethodNotAllowed {
			t.Errorf("POST %s: status %d", path, got.status)
		}
	}
}
