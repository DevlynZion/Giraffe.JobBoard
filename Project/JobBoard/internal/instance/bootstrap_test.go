package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func postJSON(t *testing.T, port int, path string, payload any) (int, []byte) {
	t.Helper()
	resp, body := postWith(t, port, path, payload, nil)
	return resp.StatusCode, body
}

func postWith(t *testing.T, port int, path string, payload any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "k-"+path)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestInvitationLinkPointsAtTheInstance(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	port := r.running.Port
	code, _, err := ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, body := postJSON(t, port, "/api/v1/bootstrap/begin", map[string]string{"code": code, "name": "zion"})
	var cer struct {
		Data struct {
			CeremonyID string          `json:"ceremony_id"`
			Options    json.RawMessage `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &cer); err != nil {
		t.Fatal(err)
	}
	cred, _, err := passkeytest.New(passkey.LocalOrigin(port)).Register(cer.Data.Options)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := postWith(t, port, "/api/v1/bootstrap/finish", map[string]any{"ceremony_id": cer.Data.CeremonyID, "credential": json.RawMessage(cred)}, nil)
	cookies := resp.Cookies()
	if resp.StatusCode != http.StatusCreated || len(cookies) != 1 {
		t.Fatalf("bootstrap = %d %s", resp.StatusCode, body)
	}
	headers := map[string]string{
		"Cookie":           cookies[0].Name + "=" + cookies[0].Value,
		session.CSRFHeader: session.CSRFToken(cookies[0].Value),
	}
	_, body = postWith(t, port, "/api/v1/invitations", map[string]string{}, headers)
	var refused struct {
		Error struct {
			Details struct {
				StepUpID string `json:"step_up_id"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &refused); err != nil || refused.Error.Details.StepUpID == "" {
		t.Fatalf("invite without a step-up: %s", body)
	}
	approveStepUp(t, dir, refused.Error.Details.StepUpID)
	headers[stepup.Header] = refused.Error.Details.StepUpID
	_, body = postWith(t, port, "/api/v1/invitations", map[string]string{}, headers)
	var issued struct {
		Data struct {
			Code    string `json:"code"`
			JoinURL string `json:"join_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &issued); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("http://localhost:%d/join?code=%s", port, issued.Data.Code); issued.Data.Code == "" || issued.Data.JoinURL != want {
		t.Fatalf("join_url = %q, want %q; body %s", issued.Data.JoinURL, want, body)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
}

func approveStepUp(t *testing.T, dir, id string) {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var sessionID int64
	if err := st.Task.Reader.QueryRow(`SELECT max(id) FROM web_session`).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	if err := stepup.New(st).Approve(context.Background(), id, sessionID); err != nil {
		t.Fatal(err)
	}
}

func TestFirstStartWritesTheBootstrapCodeFileAndJoinLink(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	code, found, err := ReadBootstrapCode(dir)
	if err != nil || !found {
		t.Fatalf("ReadBootstrapCode = %q, %v, %v", code, found, err)
	}
	printed := bootstrapLine.FindStringSubmatch(r.stdout.String())
	if printed == nil || printed[1] != code {
		t.Fatalf("file code %q, stdout %q", code, r.stdout.String())
	}
	if want := "First administrator: open " + JoinURL(r.running.Port); !strings.Contains(r.stdout.String(), want) {
		t.Fatalf("stdout %q, want %q", r.stdout.String(), want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(BootstrapCodePath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("bootstrap-code mode = %o, want 600", mode)
		}
	}

	again := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := again.stop(); err != nil {
		t.Fatal(err)
	}
	if out := again.stdout.String(); strings.Contains(out, "Bootstrap code") || !strings.Contains(out, JoinURL(again.running.Port)) {
		t.Fatalf("restart before use: stdout %q", out)
	}
	if after, _, _ := ReadBootstrapCode(dir); after != code {
		t.Fatalf("restart changed the code file to %q", after)
	}
}

func TestBootstrapThroughTheInstanceRemovesTheCodeFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	code, _, err := ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	status, body := postJSON(t, r.running.Port, "/api/v1/bootstrap/begin", map[string]string{"code": code, "name": "zion"})
	if status != http.StatusOK {
		t.Fatalf("begin = %d %s", status, body)
	}
	var cer struct {
		Data struct {
			CeremonyID string          `json:"ceremony_id"`
			Options    json.RawMessage `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &cer); err != nil {
		t.Fatal(err)
	}
	cred, _, err := passkeytest.New(passkey.LocalOrigin(r.running.Port)).Register(cer.Data.Options)
	if err != nil {
		t.Fatal(err)
	}
	status, body = postJSON(t, r.running.Port, "/api/v1/bootstrap/finish", map[string]any{"ceremony_id": cer.Data.CeremonyID, "credential": json.RawMessage(cred)})
	if status != http.StatusCreated || !strings.Contains(string(body), `"account":"zion"`) {
		t.Fatalf("finish = %d %s", status, body)
	}
	if _, found, _ := ReadBootstrapCode(dir); found {
		t.Fatal("bootstrap-code file still there after use")
	}
	status, body = postJSON(t, r.running.Port, "/api/v1/join/begin", map[string]string{"code": code, "name": "mallory"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "invitation code is not valid") {
		t.Fatalf("join with the bootstrap code = %d %s", status, body)
	}
	status, body = postJSON(t, r.running.Port, "/api/v1/bootstrap/begin", map[string]string{"code": code, "name": "mallory"})
	if status != http.StatusForbidden {
		t.Fatalf("second use = %d %s", status, body)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}

	again := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := again.stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(again.stdout.String(), "First administrator") {
		t.Fatalf("restart after use printed the join link: %q", again.stdout.String())
	}
}

func TestStaleBootstrapCodeFileIsRemovedAtStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Task.Writer.Exec(`UPDATE instance SET bootstrap_code_hash = NULL, bootstrap_used_at = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	again := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := again.stop(); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := ReadBootstrapCode(dir); found {
		t.Fatal("a used bootstrap code's file survived a restart")
	}
}

func TestRemoveBootstrapCodeIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, SecretsDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteBootstrapCode(dir, "CODE"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := RemoveBootstrapCode(dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, found, err := ReadBootstrapCode(dir); found || err != nil {
		t.Fatalf("found %v, %v", found, err)
	}
}
