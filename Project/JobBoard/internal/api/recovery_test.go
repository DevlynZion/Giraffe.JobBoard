package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newRecoveryFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	pipeline := write.New(f.store, time.Now)
	recoveries := recovery.New(f.store, pipeline, f.stepUps)
	recoveries.BaseURL = passkey.LocalOrigin(7744)
	passkeys := passkey.New(f.store, session.NewService(f.store, nil))
	passkeys.Origins = []string{passkey.LocalOrigin(7744)}
	passkeys.Pipeline = pipeline
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Passkeys: passkeys, Recoveries: recoveries}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	if _, err := f.store.Task.Writer.Exec(`INSERT INTO passkey (account_id, credential_id, public_key, name, created_at) VALUES (2, x'01', x'01', 'Lost phone', 1)`); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *boardsFixture) issueRecovery() issuedRecoveryView {
	f.t.Helper()
	rec := f.admin(http.MethodPost, recoveryCodesPath, `{"account":"bob"}`)
	var b struct {
		Data    issuedRecoveryView `json:"data"`
		ActedAs string             `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != http.StatusCreated || b.ActedAs != "alice" {
		f.t.Fatalf("issue: status %d body %s", rec.Code, rec.Body.String())
	}
	return b.Data
}

func (f *boardsFixture) recover(begin map[string]any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, _ := json.Marshal(begin)
	rec := f.call(http.MethodPost, recoverPrefix+"/begin", "", string(raw), "")
	if rec.Code != http.StatusOK {
		return rec
	}
	id, options := ceremonyFrom(f.t, rec)
	cred, _, err := passkeytest.New(passkey.LocalOrigin(7744)).Register(options)
	if err != nil {
		f.t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]any{"ceremony_id": id, "name": "Laptop", "credential": json.RawMessage(cred)})
	return f.call(http.MethodPost, recoverPrefix+"/finish", "", string(raw), "")
}

func (f *boardsFixture) oldPasskeyRevoked() bool {
	f.t.Helper()
	var revoked bool
	if err := f.store.Task.Reader.QueryRow(`SELECT revoked_at IS NOT NULL FROM passkey WHERE name = 'Lost phone'`).Scan(&revoked); err != nil {
		f.t.Fatal(err)
	}
	return revoked
}

func TestIssueAndRecoverOverHTTPRevokesOldPasskeysByDefault(t *testing.T) {
	f := newRecoveryFixture(t)
	issued := f.issueRecovery()
	if issued.Account != "bob" || issued.CreatedBy != "alice" || issued.ExpiresAt == "" || issued.Code == "" || issued.RecoverURL != "http://localhost:7744/recover?code="+issued.Code {
		t.Fatalf("issued = %+v", issued)
	}
	rec := f.recover(map[string]any{"code": issued.Code})
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"account":"bob"`) {
		t.Fatalf("recover: status %d body %s", rec.Code, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != session.CookieName || !cookies[0].HttpOnly {
		t.Fatalf("cookies = %v", cookies)
	}
	if !f.oldPasskeyRevoked() {
		t.Error("the old passkey still works")
	}
	if again := f.recover(map[string]any{"code": issued.Code}); again.Code != http.StatusForbidden || !strings.Contains(again.Body.String(), "already been used") {
		t.Fatalf("second use: status %d body %s", again.Code, again.Body.String())
	}
}

func TestRecoverOverHTTPCanKeepOldPasskeys(t *testing.T) {
	f := newRecoveryFixture(t)
	rec := f.recover(map[string]any{"code": f.issueRecovery().Code, "revoke_old_passkeys": false})
	if rec.Code != http.StatusCreated || f.oldPasskeyRevoked() {
		t.Errorf("status %d, old passkey revoked %v, body %s", rec.Code, f.oldPasskeyRevoked(), rec.Body.String())
	}
}

func TestRecoveryRefusals(t *testing.T) {
	f := newRecoveryFixture(t)
	for _, c := range []struct {
		name, path, account, payload string
		status                       int
	}{
		{"own account", recoveryCodesPath, boardsAlice, `{"account":"alice"}`, http.StatusForbidden},
		{"agent caller", recoveryCodesPath, boardsRobot, `{"account":"bob"}`, http.StatusForbidden},
		{"no caller", recoveryCodesPath, "", `{"account":"bob"}`, http.StatusUnauthorized},
		{"unknown account", recoveryCodesPath, boardsAlice, `{"account":"nobody"}`, http.StatusNotFound},
		{"bad JSON", recoveryCodesPath, boardsAlice, `{`, http.StatusBadRequest},
		{"wrong code", recoverPrefix + "/begin", "", `{"code":"nope"}`, http.StatusForbidden},
		{"bad begin", recoverPrefix + "/begin", "", `{`, http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(http.MethodPost, c.path, c.account, c.payload, "")
			if rec.Code != c.status || strings.Contains(rec.Body.String(), "step_up_required") {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestRecoveryWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, path := range []string{recoveryCodesPath, recoverPrefix + "/begin"} {
		if rec := do(t, h, http.MethodPost, path, body(`{}`), withKey()); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500", path, rec.Code)
		}
	}
}
