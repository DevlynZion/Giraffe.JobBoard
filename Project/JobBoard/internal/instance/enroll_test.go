package instance

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
)

func TestRunServesEnrollmentWithLockout(t *testing.T) {
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	enroll := func() int {
		t.Helper()
		url := fmt.Sprintf("http://127.0.0.1:%d%s/enroll", r.running.Port, api.APIPrefix)
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"credential":"jbe_nope","worktree_folder":"a"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(api.HeaderIdempotencyKey, "k")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for i := range api.AuthFailureLimit {
		if status := enroll(); status != http.StatusForbidden {
			t.Fatalf("wrong credential %d: status %d", i+1, status)
		}
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", r.running.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	text, err := io.ReadAll(resp.Body)
	if want := fmt.Sprintf("jobboard_failed_sign_ins_total %d\n", api.AuthFailureLimit); err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(text), want) {
		t.Errorf("GET /metrics = %d %s (%v), want %q", resp.StatusCode, text, err, want)
	}
	if status := enroll(); status != http.StatusTooManyRequests {
		t.Errorf("wrong credential after %d failures: status %d", api.AuthFailureLimit, status)
	}
}
