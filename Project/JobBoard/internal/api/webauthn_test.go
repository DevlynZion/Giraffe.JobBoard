package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type fakeSessions struct {
	calls []session.Presented
	p     auth.Principal
	err   error
}

func (f *fakeSessions) Authenticate(_ context.Context, p session.Presented) (auth.Principal, error) {
	f.calls = append(f.calls, p)
	return f.p, f.err
}

func sessionHandler(t *testing.T, tokens TokenVerifier, sessions SessionVerifier) *Handler {
	t.Helper()
	h, _ := newTestHandler(t, whoamiRoute)
	h.authn = NewAuthenticator(tokens, sessions)
	return h
}

func cookieRequest(method, target, value string, body io.Reader, headers map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.Host = "localhost:7744"
	if value != "" {
		req.AddCookie(session.Cookie(value, time.Now().Add(time.Hour), true))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCookieSessionGivesThePrincipal(t *testing.T) {
	value, _ := session.NewValue()
	s := &fakeSessions{p: auth.Principal{AccountID: 5, Kind: auth.KindHuman, Name: "alice", SessionID: 8, Scope: auth.ScopeFull}}
	h := sessionHandler(t, &fakeVerifier{}, s)
	rec := serve(h, cookieRequest(http.MethodGet, APIPrefix+"/test/whoami", value, nil, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if len(s.calls) != 1 || s.calls[0].Value != value || s.calls[0].SourceIP != "192.0.2.1" {
		t.Fatalf("calls = %+v", s.calls)
	}
}

func TestBearerTokenWinsOverTheCookie(t *testing.T) {
	value, _ := session.NewValue()
	v := &fakeVerifier{p: auth.Principal{AccountID: 9, Kind: auth.KindAgent, Name: "claude@wt", TokenID: 4}}
	s := &fakeSessions{p: auth.Principal{AccountID: 5}}
	h := sessionHandler(t, v, s)
	rec := serve(h, cookieRequest(http.MethodPost, APIPrefix+"/test/items", value, body(`{"name":"x"}`), withKey(HeaderAuthorization, "Bearer jbt_x")))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if len(s.calls) != 0 || len(v.calls) != 1 {
		t.Fatalf("session calls %d token calls %d", len(s.calls), len(v.calls))
	}
}

func TestCSRFIsRequiredOnCookieWrites(t *testing.T) {
	value, _ := session.NewValue()
	other, _ := session.NewValue()
	s := &fakeSessions{p: auth.Principal{AccountID: 5, Kind: auth.KindHuman, Name: "alice", SessionID: 8}}
	h := sessionHandler(t, nil, s)
	cases := []struct {
		name    string
		method  string
		target  string
		body    string
		headers map[string]string
		want    int
	}{
		{"missing", http.MethodPost, "/test/items", `{"name":"x"}`, withKey(), http.StatusForbidden},
		{"wrong", http.MethodPost, "/test/items", `{"name":"x"}`, withKey(HeaderCSRF, session.CSRFToken(other)), http.StatusForbidden},
		{"wrong on delete", http.MethodDelete, "/test/items/1", ``, withKey(HeaderCSRF, "nope"), http.StatusForbidden},
		{"missing on put", http.MethodPut, "/test/items/1", ``, withKey(), http.StatusForbidden},
		{"missing on patch", http.MethodPatch, "/test/items/1", ``, withKey(), http.StatusForbidden},
		{"header", http.MethodPost, "/test/items", `{"name":"x"}`, withKey(HeaderCSRF, session.CSRFToken(value)), http.StatusCreated},
		{"get needs none", http.MethodGet, "/test/items", ``, nil, http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := serve(h, cookieRequest(c.method, APIPrefix+c.target, value, strings.NewReader(c.body), c.headers))
			if rec.Code != c.want {
				t.Fatalf("status %d, want %d; body %s", rec.Code, c.want, rec.Body.String())
			}
			if c.want == http.StatusForbidden && decodeErr(t, rec).Error.Code != string(contract.Forbidden) {
				t.Fatalf("code = %s", decodeErr(t, rec).Error.Code)
			}
		})
	}
}

func TestCSRFFromAFormField(t *testing.T) {
	value, _ := session.NewValue()
	s := &fakeSessions{p: auth.Principal{AccountID: 5, Kind: auth.KindHuman, Name: "alice", SessionID: 8}}
	var seen string
	h, _ := newTestHandler(t, func(r *Router) {
		r.Post(APIPrefix+"/test/form", func(w http.ResponseWriter, req *http.Request) {
			seen = req.PostForm.Get("title")
			WriteActed(w, http.StatusOK, seen, "alice")
		})
	})
	h.authn = NewAuthenticator(nil, s)
	form := url.Values{session.CSRFField: {session.CSRFToken(value)}, "title": {"hello"}}
	headers := map[string]string{HeaderIdempotencyKey: "k", "Content-Type": "application/x-www-form-urlencoded"}
	rec := serve(h, cookieRequest(http.MethodPost, APIPrefix+"/test/form", value, strings.NewReader(form.Encode()), headers))
	if rec.Code != http.StatusOK || seen != "hello" {
		t.Fatalf("status %d body %s seen %q", rec.Code, rec.Body.String(), seen)
	}
	form.Set(session.CSRFField, "wrong")
	rec = serve(h, cookieRequest(http.MethodPost, APIPrefix+"/test/form", value, strings.NewReader(form.Encode()), headers))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong form token: status %d", rec.Code)
	}
}

func TestSessionErrorsComeBeforeCSRF(t *testing.T) {
	value, _ := session.NewValue()
	s := &fakeSessions{err: errTokenRequired}
	h := sessionHandler(t, nil, s)
	rec := serve(h, cookieRequest(http.MethodPost, APIPrefix+"/test/items", value, body(`{}`), withKey()))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rec.Code)
	}
}

type webauthnFixture struct {
	t        *testing.T
	st       *store.Store
	h        *Handler
	tokens   *token.Service
	sessions *session.Service
	passkeys *passkey.Service
	authn    *passkeytest.Authenticator
}

func newWebauthnFixture(t *testing.T) *webauthnFixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Task.Writer.Exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	f := &webauthnFixture{t: t, st: st}
	f.tokens = token.NewService(st, nil)
	f.tokens.Logger = quiet
	f.sessions = session.NewService(st, nil)
	f.sessions.Logger = quiet
	f.passkeys = passkey.New(st, f.sessions)
	f.passkeys.Origins = []string{passkey.LocalOrigin(7744)}
	f.passkeys.Logger = quiet
	f.authn = passkeytest.New(passkey.LocalOrigin(7744))
	h, err := buildHandler(quietLogger(), Deps{Passkeys: f.passkeys}, openapiFragments(), registered())
	if err != nil {
		t.Fatalf("buildHandler: %v", err)
	}
	h.authn = NewAuthenticator(f.tokens, f.sessions)
	f.h = h
	return f
}

func (f *webauthnFixture) account(name, kind string) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, ?)`, name, name, kind, time.Now().UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *webauthnFixture) token(accountID int64) string {
	f.t.Helper()
	issued, err := f.tokens.Issue(context.Background(), accountID, "", time.Time{}, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return issued.Token
}

type ceremonyEnvelope struct {
	Data struct {
		CeremonyID string          `json:"ceremony_id"`
		Options    json.RawMessage `json:"options"`
	} `json:"data"`
}

func (f *webauthnFixture) call(method, path, cookie string, payload any, headers map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	var rd io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			f.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	all := map[string]string{HeaderIdempotencyKey: "k-" + path, "Content-Type": "application/json", "User-Agent": "Firefox/140"}
	for k, v := range headers {
		all[k] = v
	}
	req := cookieRequest(method, webauthnPrefix+path, cookie, rd, all)
	req.RemoteAddr = "127.0.0.1:50000"
	return serve(f.h, req)
}

func ceremonyFrom(t *testing.T, rec *httptest.ResponseRecorder) (string, json.RawMessage) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("begin: status %d body %s", rec.Code, rec.Body.String())
	}
	var env ceremonyEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data.CeremonyID, env.Data.Options
}

func (f *webauthnFixture) registerFirst(accountID int64) {
	f.t.Helper()
	ctx := context.Background()
	created, err := f.sessions.Create(ctx, accountID, session.Client{SourceIP: "127.0.0.1"})
	if err != nil {
		f.t.Fatalf("sessions.Create: %v", err)
	}
	p := auth.Principal{AccountID: accountID, Kind: auth.KindHuman, SessionID: created.ID, Scope: auth.ScopeFull}
	cer, err := f.passkeys.BeginRegistration(ctx, p, passkey.Client{SourceIP: "127.0.0.1"})
	if err != nil {
		f.t.Fatalf("BeginRegistration: %v", err)
	}
	body, _, err := f.authn.Register(cer.Options)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.passkeys.FinishRegistration(ctx, p, cer.ID, "Laptop", body, passkey.Client{SourceIP: "127.0.0.1"}); err != nil {
		f.t.Fatalf("FinishRegistration: %v", err)
	}
}

func (f *webauthnFixture) signIn() (*http.Cookie, string) {
	f.t.Helper()
	id, options := ceremonyFrom(f.t, f.call(http.MethodPost, "/login/begin", "", nil, nil))
	assertion, err := f.authn.Assert(options)
	if err != nil {
		f.t.Fatal(err)
	}
	rec := f.call(http.MethodPost, "/login/finish", "", map[string]any{"ceremony_id": id, "credential": json.RawMessage(assertion)}, nil)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("login finish: status %d body %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Account   string `json:"account"`
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		f.t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		f.t.Fatalf("cookies = %v", cookies)
	}
	return cookies[0], env.Data.CSRFToken
}

func TestPasskeySignInOverHTTP(t *testing.T) {
	f := newWebauthnFixture(t)
	alice := f.account("alice", "human")
	f.registerFirst(alice)
	cookie, csrf := f.signIn()
	if cookie.Name != "jb_session" || !cookie.HttpOnly || cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("loopback cookie = %+v", cookie)
	}
	if csrf != session.CSRFToken(cookie.Value) {
		t.Fatal("answered CSRF token does not match the cookie")
	}

	rec := f.call(http.MethodGet, "/passkeys", cookie.Value, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Laptop"`) {
		t.Fatalf("list: status %d body %s", rec.Code, rec.Body.String())
	}
	if rec := f.call(http.MethodPost, "/register/begin", cookie.Value, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("cookie write without CSRF: status %d", rec.Code)
	}
	if rec := f.call(http.MethodPost, "/register/begin", cookie.Value, nil, map[string]string{HeaderCSRF: "x"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cookie write with a wrong CSRF token: status %d", rec.Code)
	}
	csrfHeader := map[string]string{HeaderCSRF: csrf}
	id, options := ceremonyFrom(t, f.call(http.MethodPost, "/register/begin", cookie.Value, nil, csrfHeader))
	cred, _, err := f.authn.Register(options)
	if err != nil {
		t.Fatal(err)
	}
	rec = f.call(http.MethodPost, "/register/finish", cookie.Value, map[string]any{"ceremony_id": id, "name": "Phone", "credential": json.RawMessage(cred)}, csrfHeader)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"name":"Phone"`) {
		t.Fatalf("register from the session: status %d body %s", rec.Code, rec.Body.String())
	}
	id, options = ceremonyFrom(t, f.call(http.MethodPost, "/reauth/begin", cookie.Value, nil, csrfHeader))
	assertion, err := f.authn.Assert(options)
	if err != nil {
		t.Fatal(err)
	}
	rec = f.call(http.MethodPost, "/reauth/finish", cookie.Value, map[string]any{"ceremony_id": id, "credential": json.RawMessage(assertion)}, csrfHeader)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "reauth_at") {
		t.Fatalf("reauth: status %d body %s", rec.Code, rec.Body.String())
	}

	if _, err := f.st.Task.Writer.Exec(`UPDATE instance SET epoch = epoch + 1`); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodGet, "/passkeys", cookie.Value, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session from an old epoch: status %d", rec.Code)
	}
}

func TestReauthNeedsTheCookie(t *testing.T) {
	f := newWebauthnFixture(t)
	alice := f.account("alice", "human")
	tok := f.token(alice)
	f.registerFirst(alice)
	rec := f.call(http.MethodPost, "/reauth/begin", "", nil, map[string]string{HeaderAuthorization: "Bearer " + tok})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reauth with a token: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestBearerTokenCannotRegisterOrRevoke(t *testing.T) {
	f := newWebauthnFixture(t)
	alice := f.account("alice", "human")
	agent := f.account("claude@wt", "agent")
	f.registerFirst(alice)
	for name, tok := range map[string]string{"human": f.token(alice), "agent": f.token(agent)} {
		t.Run(name, func(t *testing.T) {
			for _, source := range []string{"store", "env"} {
				bearer := map[string]string{HeaderAuthorization: "Bearer " + tok, HeaderTokenSource: source}
				for _, c := range []struct{ method, path string }{
					{http.MethodPost, "/register/begin"},
					{http.MethodPost, "/register/finish"},
					{http.MethodDelete, "/passkeys/1"},
				} {
					var payload any
					if c.path == "/register/finish" {
						payload = map[string]any{"ceremony_id": "x", "credential": json.RawMessage(`{}`)}
					}
					rec := f.call(c.method, c.path, "", payload, bearer)
					if rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != string(contract.Forbidden) {
						t.Fatalf("%s %s with a %s token: status %d body %s", c.method, c.path, source, rec.Code, rec.Body.String())
					}
				}
			}
		})
	}
	list, err := f.passkeys.ListPasskeys(context.Background(), alice)
	if err != nil || len(list) != 1 || !list[0].RevokedAt.IsZero() {
		t.Fatalf("passkeys = %+v, %v", list, err)
	}
}

func TestRevokedPasskeyCannotSignInOverHTTP(t *testing.T) {
	f := newWebauthnFixture(t)
	alice := f.account("alice", "human")
	f.registerFirst(alice)
	cookie, csrf := f.signIn()
	csrfHeader := map[string]string{HeaderCSRF: csrf}
	if rec := f.call(http.MethodDelete, "/passkeys/1", cookie.Value, nil, csrfHeader); rec.Code != http.StatusOK {
		t.Fatalf("revoke: status %d body %s", rec.Code, rec.Body.String())
	}
	if rec := f.call(http.MethodDelete, "/passkeys/abc", cookie.Value, nil, csrfHeader); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id: status %d", rec.Code)
	}
	id, options := ceremonyFrom(t, f.call(http.MethodPost, "/login/begin", "", nil, nil))
	assertion, _ := f.authn.Assert(options)
	rec := f.call(http.MethodPost, "/login/finish", "", map[string]any{"ceremony_id": id, "credential": json.RawMessage(assertion)}, nil)
	if rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("revoked sign-in: status %d cookies %v", rec.Code, rec.Result().Cookies())
	}
}

func TestSignInCookieIsSecureOffLoopback(t *testing.T) {
	f := newWebauthnFixture(t)
	alice := f.account("alice", "human")
	f.registerFirst(alice)
	id, options := ceremonyFrom(t, f.call(http.MethodPost, "/login/begin", "", nil, nil))
	assertion, _ := f.authn.Assert(options)
	raw, _ := json.Marshal(map[string]any{"ceremony_id": id, "credential": json.RawMessage(assertion)})
	req := cookieRequest(http.MethodPost, webauthnPrefix+"/login/finish", "", bytes.NewReader(raw), withKey())
	req.Host = "board.example.com"
	rec := serve(f.h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if c := rec.Result().Cookies(); len(c) != 1 || !c[0].Secure {
		t.Fatalf("cookies = %+v", c)
	}
}

func TestLoginBeginIsCappedPerAddress(t *testing.T) {
	f := newWebauthnFixture(t)
	f.passkeys.Now = func() time.Time { return time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC) }
	begin := func(addr string) *httptest.ResponseRecorder {
		req := cookieRequest(http.MethodPost, webauthnPrefix+"/login/begin", "", nil, withKey())
		req.RemoteAddr = addr
		return serve(f.h, req)
	}
	for i := range passkey.MaxCeremoniesPerSource {
		if rec := begin(fmt.Sprintf("127.0.0.1:%d", 50000+i)); rec.Code != http.StatusOK {
			t.Fatalf("begin %d: status %d body %s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := begin("127.0.0.1:51000")
	if rec.Code != http.StatusTooManyRequests || decodeErr(t, rec).Error.Code != string(contract.RateLimited) {
		t.Fatalf("begin over the cap: status %d body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "300" {
		t.Fatalf("Retry-After = %q", got)
	}
	if rec := begin("192.0.2.7:50000"); rec.Code != http.StatusOK {
		t.Fatalf("another address: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestWebauthnWithoutPasskeysFailsClosed(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodPost, webauthnPrefix+"/login/begin", nil, withKey())
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
}
