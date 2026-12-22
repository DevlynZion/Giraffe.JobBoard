package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newInvitationsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	pipeline := write.New(f.store, time.Now)
	invitations := invite.New(f.store, pipeline, f.stepUps)
	invitations.BaseURL = passkey.LocalOrigin(7744)
	passkeys := passkey.New(f.store, session.NewService(f.store, nil))
	passkeys.Origins = []string{passkey.LocalOrigin(7744)}
	passkeys.Pipeline = pipeline
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Passkeys: passkeys, Invitations: invitations}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func decodeInvitation(t *testing.T, rec *httptest.ResponseRecorder, status int) issuedInvitationView {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b struct {
		Data    issuedInvitationView `json:"data"`
		ActedAs string               `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if b.ActedAs != "alice" {
		t.Errorf("acted_as = %q", b.ActedAs)
	}
	return b.Data
}

func (f *boardsFixture) join(code, name string) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, _ := json.Marshal(map[string]string{"code": code, "name": name})
	rec := f.call(http.MethodPost, joinPrefix+"/begin", "", string(raw), "")
	if rec.Code != http.StatusOK {
		return rec
	}
	id, options := ceremonyFrom(f.t, rec)
	cred, _, err := passkeytest.New(passkey.LocalOrigin(7744)).Register(options)
	if err != nil {
		f.t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]any{"ceremony_id": id, "name": "Laptop", "credential": json.RawMessage(cred)})
	return f.call(http.MethodPost, joinPrefix+"/finish", "", string(raw), "")
}

func TestInviteAndJoinOverHTTP(t *testing.T) {
	f := newInvitationsFixture(t)
	issued := decodeInvitation(t, f.admin(http.MethodPost, invitationsPath, `{"suggested_name":"carol"}`), http.StatusCreated)
	if issued.Status != "pending" || issued.SuggestedName != "carol" || issued.CreatedBy != "alice" || issued.ExpiresAt == "" || issued.JoinURL != "http://localhost:7744/join?code="+issued.Code {
		t.Fatalf("issued = %+v", issued)
	}

	rec := f.join(issued.Code, "caroline")
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"account":"caroline"`) {
		t.Fatalf("join: status %d body %s", rec.Code, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != session.CookieName || !cookies[0].HttpOnly {
		t.Fatalf("cookies = %v", cookies)
	}
	if again := f.join(issued.Code, "mallory"); again.Code != http.StatusForbidden || !strings.Contains(again.Body.String(), "already been used") {
		t.Fatalf("second use: status %d body %s", again.Code, again.Body.String())
	}

	list := f.call(http.MethodGet, invitationsPath, boardsBob, "", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"status":"used"`) || !strings.Contains(list.Body.String(), `"used_by":"caroline"`) || strings.Contains(list.Body.String(), issued.Code) {
		t.Fatalf("list: status %d body %s", list.Code, list.Body.String())
	}
}

func TestRevokeInvitationOverHTTP(t *testing.T) {
	f := newInvitationsFixture(t)
	issued := decodeInvitation(t, f.admin(http.MethodPost, invitationsPath, `{}`), http.StatusCreated)
	path := invitationsPath + "/" + strconv.FormatInt(issued.ID, 10)
	revoked := decodeInvitation(t, f.admin(http.MethodDelete, path, ""), http.StatusOK)
	if revoked.Status != "revoked" || revoked.RevokedBy != "alice" || revoked.RevokedAt == "" || revoked.Code != "" {
		t.Errorf("revoked = %+v", revoked)
	}
	if rec := f.join(issued.Code, "carol"); rec.Code != http.StatusForbidden {
		t.Errorf("join with a revoked code: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestInvitationRefusals(t *testing.T) {
	f := newInvitationsFixture(t)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
	}{
		{"agent create", http.MethodPost, invitationsPath, boardsRobot, `{}`, http.StatusForbidden},
		{"agent list", http.MethodGet, invitationsPath, boardsRobot, "", http.StatusForbidden},
		{"agent revoke", http.MethodDelete, invitationsPath + "/1", boardsRobot, "", http.StatusForbidden},
		{"no caller", http.MethodPost, invitationsPath, "", `{}`, http.StatusUnauthorized},
		{"bad JSON", http.MethodPost, invitationsPath, boardsAlice, `{`, http.StatusBadRequest},
		{"taken name", http.MethodPost, invitationsPath, boardsAlice, `{"suggested_name":"bob"}`, http.StatusBadRequest},
		{"missing invitation", http.MethodDelete, invitationsPath + "/9", boardsAlice, "", http.StatusNotFound},
		{"bad ID", http.MethodDelete, invitationsPath + "/x", boardsAlice, "", http.StatusNotFound},
		{"wrong code", http.MethodPost, joinPrefix + "/begin", "", `{"code":"nope","name":"carol"}`, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			if rec := f.call(c.method, c.path, c.account, c.payload, ""); rec.Code != c.status {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestInvitationsWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, invitationsPath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("list: status = %d, want 500", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, joinPrefix+"/begin", body(`{}`), withKey()); rec.Code != http.StatusInternalServerError {
		t.Errorf("join: status = %d, want 500", rec.Code)
	}
}
