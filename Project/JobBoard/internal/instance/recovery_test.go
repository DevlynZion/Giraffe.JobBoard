package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func register(t *testing.T, port int, prefix string, begin map[string]string) (int, string) {
	t.Helper()
	status, body := postJSON(t, port, prefix+"/begin", begin)
	if status != http.StatusOK {
		t.Fatalf("%s/begin = %d %s", prefix, status, body)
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
	cred, _, err := passkeytest.New(passkey.LocalOrigin(port)).Register(cer.Data.Options)
	if err != nil {
		t.Fatal(err)
	}
	status, body = postJSON(t, port, prefix+"/finish", map[string]any{"ceremony_id": cer.Data.CeremonyID, "credential": json.RawMessage(cred)})
	return status, string(body)
}

func TestHostRecoveryCodeWorksWhileTheInstanceRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	port := r.running.Port
	bootstrap, _, err := ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	if status, body := register(t, port, "/api/v1/bootstrap", map[string]string{"code": bootstrap, "name": "zion"}); status != http.StatusCreated {
		t.Fatalf("bootstrap = %d %s", status, body)
	}
	issued, err := IssueRecoveryCode(context.Background(), dir, "zion", "test")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("http://localhost:%d/recover?code=%s", port, issued.Code); issued.Code == "" || issued.URL != want {
		t.Errorf("URL = %q, want %q", issued.URL, want)
	}
	if status, body := register(t, port, "/api/v1/recover", map[string]string{"code": issued.Code}); status != http.StatusCreated {
		t.Fatalf("recover = %d %s", status, body)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
}

func TestHostRecoveryCodeNeedsAnInstanceDataFolder(t *testing.T) {
	if _, err := IssueRecoveryCode(context.Background(), " ", "zion", "test"); !errors.Is(err, ErrNoDataDir) {
		t.Errorf("no folder: %v", err)
	}
	if _, err := IssueRecoveryCode(context.Background(), filepath.Join(t.TempDir(), "missing"), "zion", "test"); !errors.Is(err, store.ErrNoStores) {
		t.Errorf("missing folder: %v", err)
	}
}
