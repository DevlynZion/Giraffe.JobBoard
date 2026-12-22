package instance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
)

func TestRunServesCLISignIn(t *testing.T) {
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	post := func(path, payload string, out any) int {
		t.Helper()
		url := fmt.Sprintf("http://127.0.0.1:%d%s/cli-signins%s", r.running.Port, api.APIPrefix, path)
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(api.HeaderIdempotencyKey, "k")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode
	}
	var created struct {
		Data struct {
			PublicID   string `json:"public_id"`
			ApproveURL string `json:"approve_url"`
		} `json:"data"`
	}
	if status := post("", `{"client_label":"laptop"}`, &created); status != http.StatusCreated {
		t.Fatalf("create: status %d", status)
	}
	if want := fmt.Sprintf("http://localhost:%d/cli-signin/%s", r.running.Port, created.Data.PublicID); created.Data.ApproveURL != want {
		t.Errorf("approve_url = %q, want %q", created.Data.ApproveURL, want)
	}
	for i := range api.AuthFailureLimit {
		if status := post("/"+created.Data.PublicID+"/collect", `{"poll_secret":"nope"}`, nil); status != http.StatusForbidden {
			t.Fatalf("wrong secret %d: status %d", i+1, status)
		}
	}
	if status := post("/"+created.Data.PublicID+"/collect", `{"poll_secret":"nope"}`, nil); status != http.StatusTooManyRequests {
		t.Errorf("wrong secret after %d failures: status %d", api.AuthFailureLimit, status)
	}
}
