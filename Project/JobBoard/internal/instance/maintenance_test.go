package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type passkeyUser struct {
	t       *testing.T
	port    int
	authn   *passkeytest.Authenticator
	headers map[string]string
}

func newPasskeyUser(t *testing.T, dir string, port int) *passkeyUser {
	t.Helper()
	code, _, err := ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := &passkeyUser{t: t, port: port, authn: passkeytest.New(passkey.LocalOrigin(port))}
	u.ceremony("/api/v1/bootstrap", map[string]string{"code": code, "name": "zion"}, func(options any) ([]byte, error) {
		cred, _, err := u.authn.Register(options)
		return cred, err
	})
	return u
}

func (u *passkeyUser) ceremony(prefix string, begin any, prove func(options any) ([]byte, error)) []*http.Cookie {
	u.t.Helper()
	resp, body := postWith(u.t, u.port, prefix+"/begin", begin, u.headers)
	var cer struct {
		Data struct {
			CeremonyID string          `json:"ceremony_id"`
			Options    json.RawMessage `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &cer); err != nil || resp.StatusCode != http.StatusOK {
		u.t.Fatalf("%s/begin = %d %s (%v)", prefix, resp.StatusCode, body, err)
	}
	proof, err := prove(cer.Data.Options)
	if err != nil {
		u.t.Fatal(err)
	}
	resp, body = postWith(u.t, u.port, prefix+"/finish", map[string]any{"ceremony_id": cer.Data.CeremonyID, "credential": json.RawMessage(proof)}, u.headers)
	if resp.StatusCode/100 != 2 {
		u.t.Fatalf("%s/finish = %d %s", prefix, resp.StatusCode, body)
	}
	var signedIn struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &signedIn); err != nil {
		u.t.Fatal(err)
	}
	if cookies := resp.Cookies(); len(cookies) == 1 && signedIn.Data.CSRFToken != "" {
		u.headers = map[string]string{"Cookie": cookies[0].Name + "=" + cookies[0].Value, "X-CSRF-Token": signedIn.Data.CSRFToken}
	}
	return resp.Cookies()
}

func (u *passkeyUser) assert(options any) ([]byte, error) {
	return u.authn.Assert(options)
}

func (u *passkeyUser) instance() string {
	u.t.Helper()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/v1/instance", u.port), nil)
	if err != nil {
		u.t.Fatal(err)
	}
	req.Header.Set("Cookie", u.headers["Cookie"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		u.t.Fatal(err)
	}
	return string(body)
}

func TestAHumanCanSignInAndEndMaintenanceThatStartedOnTheHost(t *testing.T) {
	captured := captureDeps(t)
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	deps := <-captured
	port := r.running.Port
	u := newPasskeyUser(t, dir, port)

	if changed, err := SetMaintenance(context.Background(), dir, true, "test"); err != nil || !changed {
		t.Fatalf("SetMaintenance(on) = %v, %v", changed, err)
	}
	u.headers = nil
	if status, body := postJSON(t, port, "/api/v1/cli-signins", map[string]string{"client_label": "laptop"}); status != http.StatusServiceUnavailable || !strings.Contains(string(body), `"code":"maintenance"`) {
		t.Fatalf("a write in maintenance = %d %s", status, body)
	}
	waitFor(t, "the clock to pause", deps.Clock.Maintenance)
	paused := deps.Clock.NowITime()

	u.ceremony("/api/v1/webauthn/login", nil, u.assert)
	if got := u.instance(); !strings.Contains(got, `"maintenance":true`) {
		t.Fatalf("instance = %s", got)
	}
	u.ceremony("/api/v1/webauthn/reauth", nil, u.assert)

	path := "/api/v1/instance/maintenance"
	resp, body := postWith(t, port, path, map[string]bool{"on": false}, u.headers)
	var refused struct {
		Error struct {
			Details struct {
				StepUpID string `json:"step_up_id"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &refused); err != nil || refused.Error.Details.StepUpID == "" {
		t.Fatalf("switch without a step-up = %d %s", resp.StatusCode, body)
	}
	var session int64
	if err := deps.Store.Task.Reader.QueryRow(`SELECT MAX(id) FROM web_session`).Scan(&session); err != nil {
		t.Fatal(err)
	}
	if err := stepup.New(deps.Store).Approve(context.Background(), refused.Error.Details.StepUpID, session); err != nil {
		t.Fatal(err)
	}
	u.headers[stepup.Header] = refused.Error.Details.StepUpID
	if resp, body = postWith(t, port, path, map[string]bool{"on": false}, u.headers); resp.StatusCode != http.StatusOK {
		t.Fatalf("switch = %d %s", resp.StatusCode, body)
	}
	if got := u.instance(); !strings.Contains(got, `"maintenance":false`) {
		t.Fatalf("instance = %s", got)
	}
	waitFor(t, "the clock to run again", func() bool { return deps.Clock.NowITime() > paused })
	if grace, want := deps.Clock.GraceUntilITime(), (30 * time.Minute).Milliseconds(); grace < paused+want {
		t.Errorf("grace deadline = %d, want at least %d after the clock at %d", grace, want, paused)
	}
	if status, body := postJSON(t, port, "/api/v1/cli-signins", map[string]string{"client_label": "laptop"}); status != http.StatusCreated {
		t.Errorf("a write after maintenance = %d %s", status, body)
	}

	var last store.SecurityEvent
	err := deps.Store.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		for _, e := range events {
			if e.Event == instancesvc.EventMaintenanceOff {
				last = e
			}
		}
		return err
	})
	if err != nil || last.AccountName != "zion" || last.SessionID != session || last.SourceIP != "127.0.0.1" || last.Interface != "api" {
		t.Errorf("security event = %+v (%v), want zion's session %d from 127.0.0.1", last, err, session)
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMaintenanceNeedsAnInstanceDataFolder(t *testing.T) {
	if _, err := SetMaintenance(context.Background(), " ", true, "test"); !errors.Is(err, ErrNoDataDir) {
		t.Errorf("no folder: %v", err)
	}
	if _, err := SetMaintenance(context.Background(), filepath.Join(t.TempDir(), "missing"), true, "test"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing folder: %v", err)
	}
}
