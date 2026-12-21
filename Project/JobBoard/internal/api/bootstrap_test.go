package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const testBootstrapCode = "BOOTSTRAPBOOTSTRAPBOOTSTRA"

func newBootstrapAPIFixture(t *testing.T) *webauthnFixture {
	t.Helper()
	f := newWebauthnFixture(t)
	hash := sha256.Sum256([]byte(testBootstrapCode))
	if _, err := f.st.Task.Writer.Exec(`UPDATE instance SET bootstrap_code_hash = ? WHERE id = 1`, hash[:]); err != nil {
		t.Fatal(err)
	}
	f.passkeys.Pipeline = write.New(f.st, time.Now)
	return f
}

func (f *webauthnFixture) bootstrapCall(path string, payload any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	req := cookieRequest(http.MethodPost, bootstrapPrefix+path, "", bytes.NewReader(raw), map[string]string{
		HeaderIdempotencyKey: "k-" + path,
		"Content-Type":       "application/json",
	})
	req.RemoteAddr = "127.0.0.1:50000"
	return serve(f.h, req)
}

func (f *webauthnFixture) bootstrap(authn *passkeytest.Authenticator, code, name string) *httptest.ResponseRecorder {
	f.t.Helper()
	rec := f.bootstrapCall("/begin", map[string]string{"code": code, "name": name, "display_name": "First Admin"})
	if rec.Code != http.StatusOK {
		return rec
	}
	id, options := ceremonyFrom(f.t, rec)
	cred, _, err := authn.Register(options)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.bootstrapCall("/finish", map[string]any{"ceremony_id": id, "name": "Laptop", "credential": json.RawMessage(cred)})
}

func TestBootstrapOverHTTPSignsInTheFirstAdministrator(t *testing.T) {
	f := newBootstrapAPIFixture(t)
	rec := f.bootstrap(f.authn, testBootstrapCode, "zion")
	if rec.Code != http.StatusCreated {
		t.Fatalf("finish: status %d body %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Account   string `json:"account"`
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != session.CookieName || !cookies[0].HttpOnly {
		t.Fatalf("cookies = %v", cookies)
	}
	if env.Data.Account != "zion" || env.Data.CSRFToken != session.CSRFToken(cookies[0].Value) {
		t.Fatalf("answer = %+v", env.Data)
	}
	list := f.call(http.MethodGet, "/passkeys", cookies[0].Value, nil, nil)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"name":"Laptop"`) {
		t.Fatalf("passkeys from the bootstrap session: status %d body %s", list.Code, list.Body.String())
	}

	again := f.bootstrap(passkeytest.New(f.authn.Origin), testBootstrapCode, "mallory")
	if again.Code != http.StatusForbidden || !strings.Contains(again.Body.String(), "already been used") {
		t.Fatalf("second use: status %d body %s", again.Code, again.Body.String())
	}
}

func TestBootstrapOverHTTPRefusesAWrongCode(t *testing.T) {
	f := newBootstrapAPIFixture(t)
	rec := f.bootstrapCall("/begin", map[string]string{"code": "nope", "name": "zion"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"forbidden"`) {
		t.Fatalf("wrong code: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestBootstrapWithoutPasskeysFailsClosed(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodPost, bootstrapPrefix+"/begin", nil, withKey())
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
}
