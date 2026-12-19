package instance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestRateLimiterFollowsSettings(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir(), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := instancesvc.New(st).Init(ctx, instancesvc.ProfileSolo, "home"); err != nil {
		t.Fatal(err)
	}
	s := settings.New(st, write.New(st, time.Now))
	l, err := rateLimiter(ctx, s, instancesvc.ProfileSolo)
	if err != nil {
		t.Fatal(err)
	}
	if l.Limits() != api.SoloRateLimits() {
		t.Fatalf("default limits = %+v, want the Solo limits", l.Limits())
	}
	if err := s.Set(ctx, settings.InstanceScope(), settings.RateLimitPerAccount, json.RawMessage("600"), write.Meta{}); err != nil {
		t.Fatal(err)
	}
	l, err = rateLimiter(ctx, s, instancesvc.ProfileSolo)
	if err != nil {
		t.Fatal(err)
	}
	if want := api.SoloRateLimits().WithPerMinute(600, 0); l.Limits() != want {
		t.Fatalf("limits = %+v, want %+v", l.Limits(), want)
	}
}

func TestRepeatedBadTokensAreRateLimited(t *testing.T) {
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	url := fmt.Sprintf("http://127.0.0.1:%d%s/boards/demo/events", r.running.Port, api.APIPrefix)
	call := func() *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(api.HeaderAuthorization, "Bearer jbt_not_a_real_token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	for i := range api.AuthFailureLimit {
		if resp := call(); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bad token %d: status %d", i+1, resp.StatusCode)
		}
	}
	resp := call()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("after %d bad tokens: status %d Retry-After %q", api.AuthFailureLimit, resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}
