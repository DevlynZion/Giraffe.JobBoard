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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func postJSON(t *testing.T, port int, path string, payload any) (int, []byte) {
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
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
