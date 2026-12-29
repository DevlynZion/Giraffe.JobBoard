package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
)

const overTwoWeeks = int64(14*24*time.Hour/time.Millisecond) + 1000

var (
	hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	dialogPath  = regexp.MustCompile(`hx-post="([^"]+)" hx-trigger="jobboard:confirmed"`)
	shownPre    = regexp.MustCompile(`<pre>([^<]+)</pre>`)
)

func newAccountsFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	d := &f.site.deps
	d.Accounts = account.NewAdmin(f.store, f.pipeline, f.stepUps)
	d.AccountTokens = account.NewTokens(f.store, f.pipeline, f.tokens, f.stepUps)
	d.IdleAgents = account.NewIdle(f.store, f.pipeline, f.stepUps, func() int64 { return overTwoWeeks })
	d.Invitations = invite.New(f.store, f.pipeline, f.stepUps)
	d.Invitations.BaseURL = "http://localhost:1"
	d.Enrollments = enroll.New(f.store, f.pipeline, f.stepUps, f.tokens)
	f.robot()
	f.exec(`UPDATE account SET last_active_itime = 1`)
	return f
}

func (f *fixture) used() string {
	f.t.Helper()
	return f.text(`SELECT count(*) FROM step_up WHERE status = 'used'`)
}

func (f *fixture) ask(path string, form url.Values, wanted ...string) (string, url.Values) {
	f.t.Helper()
	got := f.submit(path, form)
	wantText(f.t, path, got, http.StatusOK, append(wanted, "<dialog", "data-modal", `data-passkey="get"`, "Approve with my passkey"), []string{"data-next"})
	if !strings.HasSuffix(got.header.Get("HX-Retarget"), "-dialog") || got.header.Get("HX-Reswap") != "innerHTML" {
		f.t.Errorf("%s: retarget %q reswap %q", path, got.header.Get("HX-Retarget"), got.header.Get("HX-Reswap"))
	}
	to := dialogPath.FindStringSubmatch(got.body)
	if to == nil {
		f.t.Fatalf("%s: no form in\n%s", path, got.body)
	}
	fields := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(got.body, -1) {
		fields.Add(m[1], html.UnescapeString(m[2]))
	}
	if !strings.Contains(got.body, `data-then="/api/v1/step-ups/`+fields.Get("step_up")+`/approve"`) {
		f.t.Errorf("%s: the dialog does not approve the step-up it sends", path)
	}
	return html.UnescapeString(to[1]), fields
}

func (f *fixture) confirm(path string, form url.Values, target string, wanted ...string) answer {
	f.t.Helper()
	before := f.used()
	to, fields := f.ask(path, form, wanted...)
	if f.used() != before {
		f.t.Errorf("%s used a step-up before it was approved", path)
	}
	if err := f.stepUps.Approve(context.Background(), fields.Get("step_up"), f.alice().SessionID); err != nil {
		f.t.Fatal(err)
	}
	got := f.submit(to, fields)
	if got.status != http.StatusOK || got.header.Get("HX-Retarget") != target || got.header.Get("HX-Reswap") != "outerHTML" {
		f.t.Fatalf("%s: status %d retarget %q reswap %q:\n%s", path, got.status, got.header.Get("HX-Retarget"), got.header.Get("HX-Reswap"), got.body)
	}
	if want := fmt.Sprint(atoi(before) + 1); f.used() != want {
		f.t.Errorf("%s: %s step-ups used, want %s", path, f.used(), want)
	}
	return got
}

func atoi(s string) (n int) {
	_, _ = fmt.Sscan(s, &n)
	return n
}

func TestAccountsPage(t *testing.T) {
	f := newAccountsFixture(t)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, state, disabled_at, disabled_by, disabled_reason, created_at) VALUES (4, 'gone', 'gone', 'agent', 'disabled', 1782723600000, 1, 'left <b>', 1)`)
	page := f.get("/accounts")
	wantText(t, "page", page, http.StatusOK, []string{
		"alice (you)", ">robot</th>\n<td>agent</td>", ">bob</th>\n<td>human</td>", "Show disabled accounts",
		"Invite a person", "Create an enrollment credential", "Create an API token", "Grant triage", "Clean up unused agents",
		`hx-post="/accounts/names/bob/tokens"`, `hx-get="/accounts/names/robot/disable"`, `href="/accounts"`,
	}, []string{"gone", `hx-post="/accounts/names/alice/tokens"`, "Secret plans"})
	wantPageHeaders(t, "accounts", page.header)

	list := f.get("/accounts/list?disabled=1", "HX-Request", "true")
	wantText(t, "with disabled", list, http.StatusOK, []string{
		`<section id="accounts-list"`, " checked", ">gone</th>", "Disabled on 2026-06-29", " by alice", "Reason: left &lt;b&gt;", `hx-post="/accounts/names/gone/enable"`,
	}, []string{"<h1>", "<b>"})
}

func TestAccountsPageIsForHumansInAWebSession(t *testing.T) {
	f := newAccountsFixture(t)
	issued, err := f.tokens.Issue(context.Background(), 3, "robot", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	bearer := []string{"Authorization", "Bearer " + issued.Token, "Idempotency-Key", "k"}
	for _, path := range []string{"/accounts", "/accounts/list", "/accounts/boards", "/accounts/clean-up", "/accounts/boards/GJ/agents", "/accounts/names/bob/disable"} {
		if got := f.call(http.MethodGet, path, "", nil, bearer...); got.status != http.StatusSeeOther || !strings.HasPrefix(got.header.Get("Location"), "/signin") {
			t.Errorf("GET %s with an agent token: status %d Location %q", path, got.status, got.header.Get("Location"))
		}
	}
	for _, aw := range accountWrites {
		path := accountsPath + strings.NewReplacer("{name}", "robot", "{key}", "GJ", "{id}", "1").Replace(aw.path)
		if got := f.call(http.MethodPost, path, "", url.Values{}, bearer...); got.status != http.StatusSeeOther {
			t.Errorf("POST %s with an agent token: status %d", path, got.status)
		}
		if got := f.call(http.MethodPost, path, f.cookie, url.Values{}, "Idempotency-Key", "k"); got.status != http.StatusForbidden {
			t.Errorf("POST %s without the CSRF token: status %d", path, got.status)
		}
	}
	if _, err := f.site.deps.WebSessions.Create(context.Background(), 3, session.Client{}); err == nil {
		t.Error("an agent got a web session")
	}
	robot := f.robot()
	robot.SessionID = f.alice().SessionID
	page := httptest.NewRequest(http.MethodGet, "/accounts", nil)
	if err := f.site.administration(f.site.accountsPage)(httptest.NewRecorder(), page, robot); contract.CodeOf(err) != contract.Forbidden {
		t.Errorf("the page for an agent: %v", err)
	}
	write := f.site.administration(f.site.administer("accounts", accountsDialogHost, accountWrites[0]))
	post := httptest.NewRequest(http.MethodPost, "/accounts/names/bob/disable", strings.NewReader(""))
	post.SetPathValue("name", "bob")
	if err := write(httptest.NewRecorder(), post, robot); contract.CodeOf(err) != contract.Forbidden {
		t.Errorf("a write by an agent: %v", err)
	}
	if n := f.text(`SELECT count(*) FROM step_up`); n != "0" {
		t.Errorf("%s step-ups were requested", n)
	}
}

func TestDisableAndEnableAnAccount(t *testing.T) {
	f := newAccountsFixture(t)
	state := func() string { return f.text(`SELECT state FROM account WHERE id = 3`) }
	wantText(t, "dialog", f.get("/accounts/names/robot/disable", "HX-Request", "true"), http.StatusOK, []string{"Disable robot", `name="reason"`, `hx-post="/accounts/names/robot/disable"`}, []string{"your own account"})
	wantText(t, "own dialog", f.get("/accounts/names/alice/disable", "HX-Request", "true"), http.StatusOK, []string{"your own account"}, nil)

	got := f.confirm("/accounts/names/robot/disable", url.Values{"reason": {`job "done" <b>`}}, "#account-3", "Disable robot (agent)", "account.disable")
	wantText(t, "disabled", got, http.StatusOK, []string{`<tr id="account-3">`, "Reason: job &#34;done&#34; &lt;b&gt;", "by alice", "/enable"}, []string{"<dialog"})
	if state() != "disabled" {
		t.Errorf("state %s", state())
	}
	if iface := f.text(`SELECT interface FROM activity WHERE action = 'account.disable'`); iface != "web" {
		t.Errorf("recorded from %q", iface)
	}
	wantText(t, "again", f.submit("/accounts/names/robot/disable", url.Values{}), http.StatusConflict, []string{"The account is already disabled."}, nil)

	got = f.confirm("/accounts/names/robot/enable", nil, "#account-3", "Enable robot (agent) again")
	wantText(t, "enabled", got, http.StatusOK, []string{"Active", `hx-get="/accounts/names/robot/disable"`}, nil)
	if state() != "active" {
		t.Errorf("state %s", state())
	}
	wantText(t, "unknown", f.submit("/accounts/names/nobody/enable", nil), http.StatusNotFound, []string{"No such account."}, nil)
}

func TestAStepUpThatCannotBeUsedIsAskedAgain(t *testing.T) {
	f := newAccountsFixture(t)
	path := "/accounts/names/robot/disable"
	_, first := f.ask(path, url.Values{"reason": {"old"}})
	_, second := f.ask(path, first, "Not done: the step-up is not approved yet. Confirm it again.")
	if second.Get("step_up") == first.Get("step_up") || second.Get("reason") != "old" || len(second["step_up"]) != 1 {
		t.Errorf("asked again with %v after %v", second, first)
	}
	if err := f.stepUps.Approve(context.Background(), second.Get("step_up"), f.alice().SessionID); err != nil {
		t.Fatal(err)
	}
	changed := url.Values{"reason": {"new"}, "step_up": second["step_up"]}
	f.ask(path, changed, "approved for different parameters", "Reason: new")
	f.ask("/accounts/names/bob/disable", second, "approved for different parameters", "Disable bob (human)")
	f.ask("/accounts/names/robot/tokens", second, "approved for a different action")
	if f.used() != "0" || f.text(`SELECT count(*) FROM account WHERE state = 'disabled'`) != "0" {
		t.Error("an account was disabled without its own confirmation")
	}
	got := f.submit(path, second)
	if got.header.Get("HX-Retarget") != "#account-3" || f.used() != "1" {
		t.Fatalf("the approved request: %s", got.body)
	}
	f.confirm("/accounts/names/robot/enable", nil, "#account-3")
	f.ask(path, second, "already used")
}

func TestInviteAPerson(t *testing.T) {
	f := newAccountsFixture(t)
	wantText(t, "taken name", f.submit("/accounts/invitations", url.Values{"suggested_name": {"bob"}}), http.StatusBadRequest, []string{"Name: name is already taken."}, nil)
	got := f.confirm("/accounts/invitations", url.Values{"suggested_name": {"carol"}}, "#invitations", "Invite another human (suggested name: carol)")
	shown := shownPre.FindAllStringSubmatch(got.body, -1)
	if len(shown) != 2 || shown[0][1] != "http://localhost:1/join?code="+shown[1][1] {
		t.Fatalf("shown once: %v", shown)
	}
	if hash := f.text(`SELECT hex(code_hash) FROM invitation WHERE id = 1`); hash != fmt.Sprintf("%X", invite.Hash(shown[1][1])) {
		t.Error("the code shown is not the one stored")
	}
	wantText(t, "reloaded", f.get("/accounts"), http.StatusOK, []string{"1 (carol)", "/accounts/invitations/1/revoke"}, []string{shown[1][1]})
	revoked := f.confirm("/accounts/invitations/1/revoke", nil, "#invitation-1", "Revoke invitation 1")
	wantText(t, "revoked", revoked, http.StatusOK, []string{"revoked by alice"}, []string{"<button"})
	wantText(t, "no number", f.submit("/accounts/invitations/x/revoke", nil), http.StatusNotFound, []string{"No such entry."}, nil)
}

func TestARepeatedCreateDoesNotShowTheSecretAgain(t *testing.T) {
	f := newAccountsFixture(t)
	to, fields := f.ask("/accounts/invitations", nil)
	if err := f.stepUps.Approve(context.Background(), fields.Get("step_up"), f.alice().SessionID); err != nil {
		t.Fatal(err)
	}
	if got := f.post(to, fields, "same"); len(shownPre.FindAllString(got.body, -1)) != 2 {
		t.Fatalf("first answer:\n%s", got.body)
	}
	again := f.post(to, fields, "same")
	wantText(t, "again", again, http.StatusOK, []string{"already sent once"}, []string{"<pre>"})
	if n := f.text(`SELECT count(*) FROM invitation`); n != "1" {
		t.Errorf("%s invitations", n)
	}
}

func TestEnrollmentCredentialsOfABoard(t *testing.T) {
	f := newAccountsFixture(t)
	path := "/accounts/boards/GJ/credentials"
	got := f.confirm(path, url.Values{"days": {"2"}, "agents": {"3"}}, "#board-access", "up to 3 agent accounts on that board within 2 days")
	shown := shownPre.FindStringSubmatch(got.body)
	if shown == nil || !strings.HasPrefix(shown[1], enroll.SecretPrefix) {
		t.Fatalf("no credential in\n%s", got.body)
	}
	wantText(t, "reloaded", f.get("/accounts/boards?board=GJ", "HX-Request", "true"), http.StatusOK, []string{"0 of 3", path + "/1/revoke"}, []string{shown[1], "<h1>"})
	revoked := f.confirm(path+"/1/revoke", nil, "#credential-1")
	wantText(t, "revoked", revoked, http.StatusOK, []string{"revoked by alice"}, []string{"<button"})
	f.confirm(path, url.Values{"days": {""}, "agents": {""}}, "#board-access", "up to 50 agent accounts", "within 30 days")
	for field, bad := range map[string][]string{"days": {"0", "x", "36501", "99999999999999999"}, "agents": {"0", "-1", "1.5"}} {
		for _, value := range bad {
			if got := f.submit(path, url.Values{field: {value}}); got.status != http.StatusBadRequest || !strings.Contains(got.body, "must be a whole number") {
				t.Errorf("%s=%s: status %d %s", field, value, got.status, got.body)
			}
		}
	}
	for _, other := range []string{"/accounts?board=SEC", "/accounts/boards?board=SEC", "/accounts/boards/SEC/agents"} {
		if got := f.get(other); got.status != http.StatusNotFound {
			t.Errorf("%s: status %d", other, got.status)
		}
	}
	if got := f.submit("/accounts/boards/SEC/credentials", nil); got.status != http.StatusNotFound {
		t.Errorf("another board: status %d", got.status)
	}
}

func TestAccountsPageWithoutABoard(t *testing.T) {
	f := newAccountsFixture(t)
	f.exec(`DELETE FROM board_member WHERE account_id = 1`)
	wantText(t, "no board", f.get("/accounts"), http.StatusOK, []string{"You are not a member of an active board."}, []string{"<select"})
}

func TestTriageIsGrantedAndRevoked(t *testing.T) {
	f := newAccountsFixture(t)
	row := "#agent-" + textMark("robot")
	triage := func() string { return f.text(`SELECT triage FROM board_member WHERE account_id = 3`) }
	got := f.confirm("/accounts/boards/GJ/agents/robot/grant", nil, row, "Grant agent robot the triage permission on board GJ")
	wantText(t, "granted", got, http.StatusOK, []string{`<tr id="` + row[1:] + `">`, "Yes", "/accounts/boards/GJ/agents/robot/revoke"}, []string{"/grant"})
	if triage() != "1" {
		t.Error("not granted")
	}
	got = f.confirm("/accounts/boards/GJ/agents/robot/revoke", nil, row)
	wantText(t, "revoked", got, http.StatusOK, []string{"No", "/accounts/boards/GJ/agents/robot/grant"}, nil)
	if triage() != "0" {
		t.Error("not revoked")
	}
}

func TestOwnTokens(t *testing.T) {
	f := newAccountsFixture(t)
	got := f.confirm("/accounts/tokens", url.Values{"label": {"laptop"}, "last_day": {"2999-01-31"}}, "#own-tokens", "labelled &#34;laptop&#34;", "2999-02-01T00:00:00Z")
	shown := shownPre.FindStringSubmatch(got.body)
	if shown == nil {
		t.Fatalf("no token in\n%s", got.body)
	}
	if p, err := f.tokens.Authenticate(context.Background(), token.Presented{Token: shown[1]}); err != nil || p.Name != "alice" {
		t.Errorf("the token shown is for %q (%v)", p.Name, err)
	}
	wantText(t, "reloaded", f.get("/accounts"), http.StatusOK, []string{"laptop", `hx-post="/accounts/tokens/1/revoke"`, "hx-confirm"}, []string{shown[1]})
	for value, want := range map[string]string{"2020-01-01": "Expires at: must be in the future.", "soon": "Last day: must be a date"} {
		wantText(t, value, f.submit("/accounts/tokens", url.Values{"label": {"x"}, "last_day": {value}}), http.StatusBadRequest, []string{want}, nil)
	}
	wantText(t, "no label", f.submit("/accounts/tokens", nil), http.StatusBadRequest, []string{"Label: is required."}, nil)

	revoked := f.submit("/accounts/tokens/1/revoke", nil)
	wantText(t, "revoked", revoked, http.StatusOK, []string{`<tr id="token-1">`, "was revoked"}, []string{"<dialog"})
	if revoked.header.Get("HX-Retarget") != "#token-1" || f.text(`SELECT revoked_at IS NOT NULL FROM api_token WHERE id = 1`) != "1" {
		t.Error("the token was not revoked")
	}
	wantText(t, "twice", f.submit("/accounts/tokens/1/revoke", nil), http.StatusConflict, []string{"already revoked"}, nil)
}

func TestTokensOfOthersNeedAStepUpEachTime(t *testing.T) {
	f := newAccountsFixture(t)
	if _, err := f.tokens.Issue(context.Background(), 3, "worktree", time.Time{}, 0); err != nil {
		t.Fatal(err)
	}
	path := "/accounts/names/robot/tokens"
	got := f.confirm(path, nil, "#account-tokens", "List the API tokens of robot (agent)", "token.list")
	wantText(t, "tokens", got, http.StatusOK, []string{"API tokens of robot", "worktree", path + "/1/revoke"}, []string{"hx-confirm"})
	f.confirm(path, nil, "#account-tokens")
	wantText(t, "as mine", f.submit("/accounts/tokens/1/revoke", nil), http.StatusNotFound, nil, nil)
	f.confirm(path+"/1/revoke", nil, "#token-1", "Revoke API token 1 of robot (agent)")
	if f.text(`SELECT revoked_at IS NOT NULL FROM api_token WHERE id = 1`) != "1" {
		t.Error("the token was not revoked")
	}
}

func TestARepeatedTokenListIsNotEmpty(t *testing.T) {
	f := newAccountsFixture(t)
	if _, err := f.tokens.Issue(context.Background(), 3, "worktree", time.Time{}, 0); err != nil {
		t.Fatal(err)
	}
	to, fields := f.ask("/accounts/names/robot/tokens", nil)
	if err := f.stepUps.Approve(context.Background(), fields.Get("step_up"), f.alice().SessionID); err != nil {
		t.Fatal(err)
	}
	wantText(t, "first", f.post(to, fields, "same"), http.StatusOK, []string{"worktree"}, nil)
	wantText(t, "again", f.post(to, fields, "same"), http.StatusOK, []string{"already used", "<dialog"}, []string{"No API tokens"})
}

func TestCleanUpPreviewsFirst(t *testing.T) {
	f := newAccountsFixture(t)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, last_active_itime, created_at) VALUES (5, 'busy', 'busy', 'agent', 1, 1)`)
	preview := f.get("/accounts/clean-up", "HX-Request", "true")
	wantText(t, "preview", preview, http.StatusOK, []string{"robot", "busy", "unused for 14 days", "Disable 2 accounts", "Nothing is disabled yet"}, []string{"alice", "bob"})
	if f.text(`SELECT count(*) FROM account WHERE state = 'disabled'`) != "0" {
		t.Error("the preview disabled accounts")
	}
	form := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(preview.body, -1) {
		form.Add(m[1], m[2])
	}
	f.exec(`UPDATE account SET last_active_itime = ? WHERE id = 5`, overTwoWeeks)
	got := f.confirm("/accounts/clean-up", form, "#clean-up", "Disable 1 agent account", "robot")
	wantText(t, "result", got, http.StatusOK, []string{"Disabled 1 (unused for 14 days): robot.", "Left 1 alone", `id="accounts-list" class="wide" hx-swap-oob="true"`, ">busy</th>"}, []string{">robot</th>"})
	if f.text(`SELECT group_concat(name) FROM account WHERE state = 'disabled'`) != "robot" {
		t.Error("the wrong accounts were disabled")
	}
	wantText(t, "nothing left", f.get("/accounts/clean-up", "HX-Request", "true"), http.StatusOK, []string{"No agent account is unused for 14 days."}, []string{"<form"})
	wantText(t, "no accounts", f.submit("/accounts/clean-up", nil), http.StatusBadRequest, []string{"must name 1 to 100"}, nil)
	wantText(t, "bad account", f.submit("/accounts/clean-up", url.Values{"account_ids": {"x"}}), http.StatusBadRequest, []string{"must be the accounts of the preview"}, nil)
}

func TestLongAccountListsAreReadInSteps(t *testing.T) {
	f := newAccountsFixture(t)
	for i := range accountRowsStep + 10 {
		f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (?1, ?2, ?2, 'agent', 1)`, 100+i, fmt.Sprintf("c%03d", i))
		f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, ?, 1)`, 100+i)
	}
	page := f.get("/accounts").body
	for name, more := range map[string]*regexp.Regexp{
		"accounts": regexp.MustCompile(`<tr id="accounts-more"><td colspan="5"><button type="button" class="secondary" hx-get="([^"]+)"`),
		"agents":   regexp.MustCompile(`<tr id="agents-more"><td colspan="3"><button type="button" class="secondary" hx-get="([^"]+)"`),
	} {
		link := more.FindStringSubmatch(page)
		if link == nil {
			t.Errorf("%s: no more rows", name)
			continue
		}
		wantText(t, name, f.get(html.UnescapeString(link[1]), "HX-Request", "true"), http.StatusOK, []string{">c059</th>", ">robot</th>"}, []string{"-more", "<table", ">c010</th>"})
	}
}

func TestNoInlineScriptsOnTheAccountsPage(t *testing.T) {
	f := newAccountsFixture(t)
	got := f.confirm("/accounts/names/robot/disable", url.Values{"reason": {"<script>x</script>"}}, "#account-3")
	dialog := f.submit("/accounts/names/bob/disable", url.Values{"reason": {`"><script>x</script>`}})
	for name, body := range map[string]string{
		"page": f.get("/accounts?disabled=1").body, "row": got.body, "dialog": dialog.body,
		"disable": f.get("/accounts/names/%3Cscript%3Ex/disable").body, "preview": f.get("/accounts/clean-up").body,
	} {
		if problems := inlineProblems(body); body == "" || len(problems) != 0 {
			t.Errorf("%s: %v", name, problems)
		}
	}
}
