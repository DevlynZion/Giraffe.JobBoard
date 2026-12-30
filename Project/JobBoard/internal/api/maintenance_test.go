package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newMaintenanceFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	maintenance := instancesvc.NewMaintenance(f.store, write.New(f.store, time.Now), f.stepUps)
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Maintenance: maintenance}, registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func inMaintenanceError(rec interface{ Result() *http.Response }, body string) bool {
	return rec.Result().StatusCode == http.StatusServiceUnavailable && strings.Contains(body, `"code":"maintenance"`)
}

func TestMaintenanceSwitchOverHTTP(t *testing.T) {
	f := newMaintenanceFixture(t)
	wantInstance := func(on string) {
		t.Helper()
		rec := f.call(http.MethodGet, instancePath, boardsRobot, "", "")
		if want := `{"data":{"instance_uid":"uid","name":"test","profile":"solo","maintenance":` + on + `,"github_configured":false}}`; rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
			t.Fatalf("instance: status %d, body %s, want %s", rec.Code, rec.Body.String(), want)
		}
	}
	wantInstance("false")
	for _, on := range []string{"true", "false"} {
		rec := f.admin(http.MethodPost, maintenancePath, `{"on":`+on+`}`)
		if want := `{"data":{"instance_uid":"uid","name":"test","profile":"solo","maintenance":` + on + `,"github_configured":false},"acted_as":"alice"}`; rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
			t.Fatalf("switch %s: status %d, body %s, want %s", on, rec.Code, rec.Body.String(), want)
		}
		wantInstance(on)
	}
}

func TestMaintenanceSwitchRefusalsOverHTTP(t *testing.T) {
	f := newMaintenanceFixture(t)
	for name, c := range map[string]struct {
		account, payload string
		status           int
	}{
		"agent":       {boardsRobot, `{"on":true}`, http.StatusForbidden},
		"no caller":   {"", `{"on":true}`, http.StatusUnauthorized},
		"no value":    {boardsAlice, `{}`, http.StatusBadRequest},
		"not a flag":  {boardsAlice, `{"on":"yes"}`, http.StatusBadRequest},
		"already off": {boardsAlice, `{"on":false}`, http.StatusConflict},
	} {
		rec := f.call(http.MethodPost, maintenancePath, c.account, c.payload, "")
		if rec.Code != c.status || strings.Contains(rec.Body.String(), "step_up_required") {
			t.Errorf("%s: status %d, body %s, want %d", name, rec.Code, rec.Body.String(), c.status)
		}
	}
}

func TestOnlyTheWritesThatEndMaintenanceAndHeartbeatsPassInMaintenance(t *testing.T) {
	f := newMaintenanceFixture(t)
	if rec := f.admin(http.MethodPost, maintenancePath, `{"on":true}`); rec.Code != http.StatusOK {
		t.Fatalf("turn on: status %d, body %s", rec.Code, rec.Body.String())
	}
	allowed := map[string]bool{
		"POST /api/v1/instance/maintenance":           true,
		"POST /api/v1/sessions/{public_id}/heartbeat": true,
		"POST /api/v1/step-ups/{id}/approve":          true,
		"POST /api/v1/step-ups/{id}/reject":           true,
		"POST /api/v1/webauthn/login/begin":           true,
		"POST /api/v1/webauthn/login/finish":          true,
		"POST /api/v1/webauthn/reauth/begin":          true,
		"POST /api/v1/webauthn/reauth/finish":         true,
	}
	refused := map[string]bool{}
	for _, rt := range f.handler.Routes() {
		name := rt.Method + " " + rt.Pattern
		rec := f.call(rt.Method, strings.NewReplacer("{", "", "}", "", "...", "").Replace(rt.Pattern), boardsAlice, "", "")
		got := inMaintenanceError(rec, rec.Body.String())
		if want := rt.IsWrite() && !allowed[name]; got != want {
			t.Errorf("%s: refused = %v (status %d, body %s), want %v", name, got, rec.Code, rec.Body.String(), want)
		}
		refused[name] = got
		delete(allowed, name)
	}
	if len(allowed) != 0 {
		t.Errorf("no such routes: %v", allowed)
	}
	for _, name := range []string{"POST /api/v1/boards/{key}/claim-next", "POST /api/v1/boards/{key}/review-next", "PATCH /api/v1/tickets/{id}", "POST /api/v1/cli-signins"} {
		if !refused[name] {
			t.Errorf("%s was not refused", name)
		}
	}
}

func TestMaintenanceRefusalComesAfterAuthenticationAndNamesTheReason(t *testing.T) {
	f := newMaintenanceFixture(t)
	if _, err := f.store.Task.Writer.Exec(`UPDATE instance SET maintenance = 1`); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodPost, APIPrefix+"/boards", "", `{}`, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no caller: status %d, want 401", rec.Code)
	}
	rec := f.call(http.MethodPost, APIPrefix+"/boards", boardsRobot, `{}`, "")
	if reason, _ := decodeErr(t, rec).Error.Details["reason"].(string); rec.Code != http.StatusServiceUnavailable || !strings.Contains(reason, "maintenance mode") {
		t.Errorf("status %d, reason %q", rec.Code, reason)
	}
}

func TestInstanceWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, instancePath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestAnyoneMayReadOnlyTheInstanceIDAndName(t *testing.T) {
	f := newMaintenanceFixture(t)
	rec := f.call(http.MethodGet, instancePath, "", "", "")
	if want := `{"data":{"instance_uid":"uid","name":"test"}}`; rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
		t.Errorf("without a credential: status %d, body %s, want %s", rec.Code, rec.Body.String(), want)
	}
	for name, headers := range map[string]map[string]string{
		"unknown token":   {HeaderAuthorization: "Bearer jbt_wrong"},
		"unknown session": {"Cookie": session.CookieName + "=wrong"},
	} {
		if rec := do(t, f.handler, http.MethodGet, instancePath, nil, headers); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, body %s, want 401", name, rec.Code, rec.Body.String())
		}
	}
}

func TestInstanceTellsSignedInAccountsWhetherGitHubIsConfigured(t *testing.T) {
	f := newMaintenanceFixture(t)
	maintenance := instancesvc.NewMaintenance(f.store, write.New(f.store, time.Now), f.stepUps)
	maintenance.GitHubConfigured = func() bool { return true }
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Maintenance: maintenance}, registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	const signedIn = `{"data":{"instance_uid":"uid","name":"test","profile":"solo","maintenance":false,"github_configured":true}}`
	for account, want := range map[string]string{boardsAlice: signedIn, boardsRobot: signedIn, "": `{"data":{"instance_uid":"uid","name":"test"}}`} {
		if rec := f.call(http.MethodGet, instancePath, account, "", ""); rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
			t.Errorf("%q: status %d, body %s, want %s", account, rec.Code, rec.Body.String(), want)
		}
	}
	rec := f.admin(http.MethodPost, maintenancePath, `{"on":true}`)
	if want := `"maintenance":true,"github_configured":true}`; rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("switch: status %d, body %s, want %s", rec.Code, rec.Body.String(), want)
	}
}

func TestInstanceTellsWhenItWasRestored(t *testing.T) {
	f := newMaintenanceFixture(t)
	if _, err := f.store.Task.Writer.Exec(`UPDATE instance SET restored_at = 1798000000123`); err != nil {
		t.Fatal(err)
	}
	rec := f.call(http.MethodGet, instancePath, boardsRobot, "", "")
	if want := `"restored_at":"2026-12-23T04:26:40.123Z"`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("instance = %s, want %s", rec.Body.String(), want)
	}
}
