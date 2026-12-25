package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type fakeVerifier struct {
	calls []token.Presented
	p     auth.Principal
	err   error
}

func (f *fakeVerifier) Authenticate(_ context.Context, p token.Presented) (auth.Principal, error) {
	f.calls = append(f.calls, p)
	return f.p, f.err
}

func whoamiRoute(r *Router) {
	r.Get(APIPrefix+"/test/whoami", func(w http.ResponseWriter, req *http.Request) {
		p, ok := PrincipalFrom(req)
		if !ok {
			WriteError(w, req, errs.ErrInternal)
			return
		}
		WriteData(w, http.StatusOK, map[string]any{"account": p.AccountID, "name": p.Name, "kind": p.Kind, "token": p.TokenID, "scope": p.Scope})
	})
}

func tokenHandler(t *testing.T, v TokenVerifier) *Handler {
	t.Helper()
	h, _ := newTestHandler(t, whoamiRoute)
	h.authn = NewTokenAuthenticator(v)
	return h
}

func TestMissingTokenIsUnauthenticated(t *testing.T) {
	v := &fakeVerifier{p: auth.Principal{AccountID: 1}}
	h := tokenHandler(t, v)
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, nil)
	if rec.Code != http.StatusUnauthorized || decodeErr(t, rec).Error.Code != string(contract.IdentityNotResolved) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if len(v.calls) != 0 {
		t.Fatal("a request without a token reached the verifier")
	}
}

func TestBearerTokenIsPassedToTheVerifier(t *testing.T) {
	v := &fakeVerifier{p: auth.Principal{AccountID: 9, Kind: auth.KindAgent, Name: "claude@wt", TokenID: 4, Scope: auth.ScopeNoAdmin}}
	h := tokenHandler(t, v)
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{
		HeaderAuthorization: "bearer  jbt_abc ",
		HeaderTokenSource:   "env",
		HeaderClientVersion: "1.4.0",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if len(v.calls) != 1 {
		t.Fatalf("verifier calls = %d", len(v.calls))
	}
	got := v.calls[0]
	if got.Token != "jbt_abc" || got.Source != token.SourceEnv || got.ClientVersion != "1.4.0" || got.SourceIP != "192.0.2.1" {
		t.Fatalf("presented = %+v", got)
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data["account"] != float64(9) || body.Data["name"] != "claude@wt" || body.Data["kind"] != "agent" || body.Data["token"] != float64(4) || body.Data["scope"] != "no_admin" {
		t.Fatalf("principal in handler = %v", body.Data)
	}
}

func TestNonBearerSchemeIsRejectedByTheVerifier(t *testing.T) {
	v := &fakeVerifier{err: errs.ErrIdentityNotResolved}
	h := tokenHandler(t, v)
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Basic YWxpY2U6cHc="})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rec.Code)
	}
	if len(v.calls) != 1 || v.calls[0].Token != "" {
		t.Fatalf("calls = %+v", v.calls)
	}
}

func TestAuthErrorsMapToContractCodes(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   contract.Code
	}{
		{errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "the API token is not valid"}), http.StatusUnauthorized, contract.IdentityNotResolved},
		{errs.With(errs.ErrAccountDisabled, errs.Details{Reason: "the token's account is disabled"}), http.StatusForbidden, contract.AccountDisabled},
	}
	for _, c := range cases {
		h := tokenHandler(t, &fakeVerifier{err: c.err})
		rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Bearer jbt_x"})
		if rec.Code != c.status || decodeErr(t, rec).Error.Code != string(c.code) {
			t.Fatalf("%v: status %d body %s", c.err, rec.Code, rec.Body.String())
		}
	}
}

func TestPrincipalWithoutAccountIsRefused(t *testing.T) {
	h := tokenHandler(t, &fakeVerifier{})
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Bearer jbt_x"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestNoAuthenticatorFailsClosed(t *testing.T) {
	h, _ := newTestHandler(t, whoamiRoute)
	h.authn = nil
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Bearer jbt_x"})
	if rec.Code != http.StatusUnauthorized || decodeErr(t, rec).Error.Code != string(contract.IdentityNotResolved) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestPublicRoutesNeedNoToken(t *testing.T) {
	h := tokenHandler(t, &fakeVerifier{err: errs.ErrIdentityNotResolved})
	for _, target := range []string{"/healthz", APIPrefix + "/openapi.json"} {
		if rec := do(t, h, http.MethodGet, target, nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", target, rec.Code)
		}
	}
}

func TestAuthenticationComesBeforeWriteChecks(t *testing.T) {
	h := tokenHandler(t, &fakeVerifier{err: errs.ErrIdentityNotResolved})
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestRouteNeedsAuth(t *testing.T) {
	noop := http.NotFoundHandler()
	cases := []struct {
		rt   Route
		want bool
	}{
		{Route{Method: http.MethodGet, Pattern: APIPrefix + "/boards", Handler: noop}, true},
		{Route{Method: http.MethodGet, Pattern: APIPrefix + "/openapi.json", Handler: noop, Public: true}, false},
		{Route{Method: http.MethodGet, Pattern: "/healthz", Handler: noop}, false},
		{Route{Method: http.MethodGet, Pattern: "/page", Handler: noop, Protected: true}, true},
	}
	for _, c := range cases {
		if got := c.rt.NeedsAuth(); got != c.want {
			t.Errorf("%s NeedsAuth = %v, want %v", c.rt.Pattern, got, c.want)
		}
	}
}

func TestTokenMiddlewareWithStore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	res, err := st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('alice', 'alice', 'human', ?)`, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := res.LastInsertId()
	svc := token.NewService(st, func() int64 { return 1 })
	svc.Logger = quietLogger()
	issued, err := svc.Issue(ctx, alice, "test", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := tokenHandler(t, svc)

	call := func(plain, source string) (int, map[string]any) {
		t.Helper()
		rec := do(t, h, http.MethodGet, APIPrefix+"/test/whoami", nil, map[string]string{HeaderAuthorization: "Bearer " + plain, HeaderTokenSource: source})
		var b struct {
			Data map[string]any `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &b)
		return rec.Code, b.Data
	}
	if code, data := call(issued.Token, "store"); code != http.StatusOK || data["name"] != "alice" || data["scope"] != "full" {
		t.Fatalf("stored token: %d %v", code, data)
	}
	if code, data := call(issued.Token, "env"); code != http.StatusOK || data["scope"] != "no_admin" {
		t.Fatalf("environment token: %d %v", code, data)
	}
	if err := svc.Revoke(ctx, issued.ID, alice); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(issued.Token, "store"); code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d", code)
	}
}
