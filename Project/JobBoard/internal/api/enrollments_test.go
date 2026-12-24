package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const testEnrollmentsPath = APIPrefix + "/boards/GJ/enrollment-credentials"

func newEnrollmentsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	for _, q := range []string{
		`INSERT INTO board (id, key, name, default_branch, created_at, updated_at) VALUES (1, 'GJ', 'Jobs', 'main', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 2, 1), (1, 3, 1)`,
	} {
		if _, err := f.store.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	enrollments := enroll.New(f.store, write.New(f.store, time.Now), f.stepUps, token.NewService(f.store, nil))
	limiter := NewRateLimiter(SoloRateLimits())
	enrollments.Limiter = limiter
	enrollments.Lockout = limiter
	enrollments.Failures = limiter
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Enrollments: enrollments}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func decodeEnrollment[T any](t *testing.T, rec *httptest.ResponseRecorder, status int, actedAs string) T {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b struct {
		Data    T      `json:"data"`
		ActedAs string `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if b.ActedAs != actedAs {
		t.Errorf("acted_as = %q, want %q", b.ActedAs, actedAs)
	}
	return b.Data
}

func (f *boardsFixture) enroll(credential, folder string) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, _ := json.Marshal(map[string]string{"credential": credential, "worktree_folder": folder})
	return f.call(http.MethodPost, enrollPath, "", string(raw), "")
}

func TestEnrollOverHTTP(t *testing.T) {
	f := newEnrollmentsFixture(t)
	issued := decodeEnrollment[issuedEnrollmentCredentialView](t, f.admin(http.MethodPost, testEnrollmentsPath, `{"lifetime_seconds":3600,"max_uses":2}`), http.StatusCreated, "alice")
	if issued.Status != "active" || issued.Board != "GJ" || issued.MaxUses != 2 || issued.CreatedBy != "alice" || !strings.HasPrefix(issued.Credential, "jbe_") {
		t.Fatalf("issued = %+v", issued)
	}
	got := decodeEnrollment[enrolledView](t, f.enroll(issued.Credential, "feat-login"), http.StatusCreated, "agent@feat-login")
	if got.Account != "agent@feat-login" || !strings.HasPrefix(got.WorktreeUID, "w_") || !token.WellFormed(got.Token) {
		t.Fatalf("enrolled = %+v", got)
	}

	rec := f.call(http.MethodPost, enrollCheckPath, "", `{"credential":"`+issued.Credential+`"}`, "")
	checked := decodeEnrollment[map[string]any](t, rec, http.StatusOK, "")
	if len(checked) != 5 || checked["board"] != "GJ" || checked["status"] != "active" || checked["expires_at"] != issued.ExpiresAt || checked["max_uses"] != 2.0 || checked["use_count"] != 1.0 {
		t.Errorf("checked = %v", checked)
	}

	list := f.call(http.MethodGet, testEnrollmentsPath, boardsBob, "", "")
	views := decodeEnrollment[[]issuedEnrollmentCredentialView](t, list, http.StatusOK, "")
	if len(views) != 1 || views[0].UseCount != 1 || views[0].Credential != "" || strings.Contains(list.Body.String(), issued.Credential) {
		t.Fatalf("list = %s", list.Body.String())
	}

	revoked := decodeEnrollment[enrollmentCredentialView](t, f.admin(http.MethodDelete, testEnrollmentsPath+"/"+strconv.FormatInt(issued.ID, 10), ""), http.StatusOK, "alice")
	if revoked.Status != "revoked" || revoked.RevokedBy != "alice" || revoked.RevokedAt == "" {
		t.Errorf("revoked = %+v", revoked)
	}
	rec = f.enroll(issued.Credential, "feat-login")
	if e := decodeErr(t, rec); rec.Code != http.StatusForbidden || e.Error.Code != "not_enrolled" {
		t.Errorf("enroll with a revoked credential: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestEnrollmentRefusals(t *testing.T) {
	f := newEnrollmentsFixture(t)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
	}{
		{"agent create", http.MethodPost, testEnrollmentsPath, boardsRobot, `{}`, http.StatusForbidden},
		{"agent list", http.MethodGet, testEnrollmentsPath, boardsRobot, "", http.StatusForbidden},
		{"agent revoke", http.MethodDelete, testEnrollmentsPath + "/1", boardsRobot, "", http.StatusForbidden},
		{"no caller", http.MethodPost, testEnrollmentsPath, "", `{}`, http.StatusUnauthorized},
		{"bad JSON", http.MethodPost, testEnrollmentsPath, boardsAlice, `{`, http.StatusBadRequest},
		{"no uses", http.MethodPost, testEnrollmentsPath, boardsAlice, `{"max_uses":0}`, http.StatusBadRequest},
		{"unknown board", http.MethodGet, APIPrefix + "/boards/NOPE/enrollment-credentials", boardsAlice, "", http.StatusNotFound},
		{"missing credential", http.MethodDelete, testEnrollmentsPath + "/9", boardsAlice, "", http.StatusNotFound},
		{"bad ID", http.MethodDelete, testEnrollmentsPath + "/x", boardsAlice, "", http.StatusNotFound},
		{"enroll bad JSON", http.MethodPost, enrollPath, "", `{`, http.StatusBadRequest},
		{"check bad JSON", http.MethodPost, enrollCheckPath, "", `{`, http.StatusBadRequest},
		{"check without a credential", http.MethodPost, enrollCheckPath, "", `{}`, http.StatusBadRequest},
		{"check a wrong credential", http.MethodPost, enrollCheckPath, "", `{"credential":"jbe_x"}`, http.StatusForbidden},
		{"enroll without a folder", http.MethodPost, enrollPath, "", `{"credential":"jbe_x"}`, http.StatusBadRequest},
		{"enroll with a wrong credential", http.MethodPost, enrollPath, "", `{"credential":"jbe_x","worktree_folder":"a"}`, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			if rec := f.call(c.method, c.path, c.account, c.payload, ""); rec.Code != c.status {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestEnrollmentsWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, testEnrollmentsPath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("list: status = %d, want 500", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, enrollPath, body(`{}`), withKey()); rec.Code != http.StatusInternalServerError {
		t.Errorf("enroll: status = %d, want 500", rec.Code)
	}
}

func TestAllowEnrollmentPerSource(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	for range enrollsPerMinute {
		if err := l.AllowEnrollment("a"); err != nil {
			t.Fatal(err)
		}
	}
	if wait := retryAfter(t, l.AllowEnrollment("a")); wait > 2*time.Second+time.Millisecond {
		t.Errorf("retry after %v", wait)
	}
	if err := l.AllowEnrollment("b"); err != nil {
		t.Errorf("another address: %v", err)
	}
	if err := l.AllowSignIn("a"); err != nil {
		t.Errorf("a CLI sign-in from the same address: %v", err)
	}
	c.advance(2*time.Second + time.Millisecond)
	if err := l.AllowEnrollment("a"); err != nil {
		t.Errorf("after the wait: %v", err)
	}
}
