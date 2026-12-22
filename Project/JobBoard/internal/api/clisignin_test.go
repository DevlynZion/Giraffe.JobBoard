package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
)

type cliSignInFixture struct {
	*webauthnFixture
}

func newCLISignInFixture(t *testing.T) *cliSignInFixture {
	t.Helper()
	f := &cliSignInFixture{newWebauthnFixture(t)}
	signIns := clisignin.New(f.st, f.tokens)
	signIns.BaseURL = passkey.LocalOrigin(7744)
	signIns.Wait = time.Millisecond
	limiter := NewRateLimiter(SoloRateLimits())
	signIns.Limiter = limiter
	h, err := buildHandler(quietLogger(), Deps{Passkeys: f.passkeys, CLISignIns: signIns}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = NewAuthenticator(f.tokens, f.sessions)
	f.h = h
	return f
}

func (f *cliSignInFixture) post(path, cookie, payload string, headers ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := cookieRequest(http.MethodPost, cliSignInsPath+path, cookie, body(payload), withKey(headers...))
	req.RemoteAddr = "127.0.0.1:50000"
	return serve(f.h, req)
}

func cliSignInData[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var env struct {
		Data T `json:"data"`
	}
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func TestCLISignInOverHTTP(t *testing.T) {
	f := newCLISignInFixture(t)
	alice := f.account("alice", "human")
	f.registerFirst(alice)
	cookie, csrf := f.signIn()

	created := cliSignInData[createdCLISignInView](t, f.post("", "", `{"client_label":"laptop"}`), http.StatusCreated)
	if created.ExpiresIn != 600 || created.ApproveURL != "http://localhost:7744/cli-signin/"+created.PublicID || len(created.UserCode) != 9 {
		t.Fatalf("created = %+v", created)
	}
	path := "/" + created.PublicID
	secret := `{"poll_secret":"` + created.PollSecret + `"}`
	if got := cliSignInData[collectedCLISignInView](t, f.post(path+"/collect", "", secret), http.StatusOK); got != (collectedCLISignInView{Status: "pending"}) {
		t.Fatalf("before approval = %+v", got)
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no CSRF token": f.post(path+"/approve", cookie.Value, ""),
		"bearer token":  f.post(path+"/approve", "", "", HeaderAuthorization, "Bearer "+f.token(alice)),
		"wrong secret":  f.post(path+"/collect", "", `{"poll_secret":"nope"}`),
	} {
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d body %s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := f.post(path+"/approve", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("approve without a credential: status %d", rec.Code)
	}

	approved := cliSignInData[cliSignInView](t, f.post(path+"/approve", cookie.Value, "", HeaderCSRF, csrf), http.StatusOK)
	if approved.Status != "approved" || approved.ClientLabel != "laptop" || approved.UserCode != created.UserCode {
		t.Errorf("approved = %+v", approved)
	}
	got := cliSignInData[collectedCLISignInView](t, f.post(path+"/collect", "", secret), http.StatusOK)
	if got.Status != "collected" || got.Account != "alice" {
		t.Fatalf("collected = %+v", got)
	}
	if rec := f.call(http.MethodGet, "/passkeys", "", nil, map[string]string{HeaderAuthorization: "Bearer " + got.Token}); rec.Code != http.StatusOK {
		t.Errorf("the collected token: status %d body %s", rec.Code, rec.Body.String())
	}
	if rec := f.post(path+"/collect", "", secret); rec.Code != http.StatusConflict {
		t.Errorf("collect twice: status %d", rec.Code)
	}
}

func TestRejectCLISignInOverHTTP(t *testing.T) {
	f := newCLISignInFixture(t)
	f.registerFirst(f.account("alice", "human"))
	cookie, csrf := f.signIn()
	created := cliSignInData[createdCLISignInView](t, f.post("", "", `{"client_label":"laptop"}`), http.StatusCreated)
	path := "/" + created.PublicID

	if _, err := f.st.Task.Writer.Exec(`UPDATE web_session SET last_reauth_at = last_reauth_at - 301000`); err != nil {
		t.Fatal(err)
	}
	if rec := f.post(path+"/reject", cookie.Value, "", HeaderCSRF, csrf); rec.Code != http.StatusForbidden {
		t.Errorf("without a recent re-authentication: status %d", rec.Code)
	}
	if _, err := f.st.Task.Writer.Exec(`UPDATE web_session SET last_reauth_at = last_reauth_at + 301000`); err != nil {
		t.Fatal(err)
	}
	if got := cliSignInData[cliSignInView](t, f.post(path+"/reject", cookie.Value, "", HeaderCSRF, csrf), http.StatusOK); got.Status != "rejected" {
		t.Errorf("rejected = %+v", got)
	}
	got := cliSignInData[collectedCLISignInView](t, f.post(path+"/collect", "", `{"poll_secret":"`+created.PollSecret+`"}`), http.StatusOK)
	if got != (collectedCLISignInView{Status: "rejected"}) {
		t.Errorf("collect = %+v", got)
	}
}

func TestStartingCLISignInsIsRateLimited(t *testing.T) {
	f := newCLISignInFixture(t)
	for i := range signInsPerMinute {
		if rec := f.post("", "", `{"client_label":"laptop"}`); rec.Code != http.StatusCreated {
			t.Fatalf("sign-in %d: status %d body %s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := f.post("", "", `{"client_label":"laptop"}`)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("status %d Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestAllowSignInPerSource(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	for range signInsPerMinute {
		if err := l.AllowSignIn("a"); err != nil {
			t.Fatal(err)
		}
	}
	if wait := retryAfter(t, l.AllowSignIn("a")); wait > 6*time.Second+time.Millisecond {
		t.Errorf("retry after %v", wait)
	}
	if err := l.AllowSignIn("b"); err != nil {
		t.Errorf("another address: %v", err)
	}
	c.advance(6*time.Second + time.Millisecond)
	if err := l.AllowSignIn("a"); err != nil {
		t.Errorf("after the wait: %v", err)
	}

	small := limiterAt(c, RateLimits{Global: RateLimit{PerSecond: 1, Burst: 1}})
	if err := small.AllowSignIn("a"); err != nil {
		t.Fatal(err)
	}
	retryAfter(t, small.AllowSignIn("b"))
}

func TestCollectCLISignInIsALongPoll(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, rt := range h.Routes() {
		if rt.Pattern == cliSignInsPath+"/{public_id}/collect" {
			if rt.WriteTimeout != LongPollWriteTimeout || !rt.Public {
				t.Errorf("route = %+v", rt)
			}
			return
		}
	}
	t.Fatal("the collect route is not registered")
}

func TestCLISignInsWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, path := range []string{"", "/x/approve", "/x/reject", "/x/collect"} {
		if rec := do(t, h, http.MethodPost, cliSignInsPath+path, body(`{}`), withKey()); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500", path, rec.Code)
		}
	}
}
