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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

func TestRateLimiterFollowsSettings(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.DataDir(t), store.Options{AppVersion: "test"})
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

const authenticatedTestPath = api.APIPrefix + "/test-authenticated"

func init() {
	api.Register(func(r *api.Router) {
		r.Get(authenticatedTestPath, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
	})
}

func captureDeps(t *testing.T) <-chan Deps {
	t.Helper()
	captured := make(chan Deps, 1)
	jobsMu.Lock()
	saved := jobFactories
	jobsMu.Unlock()
	t.Cleanup(func() {
		jobsMu.Lock()
		jobFactories = saved
		jobsMu.Unlock()
	})
	RegisterJobs(func(d Deps) []scheduler.Job {
		select {
		case captured <- d:
		default:
		}
		return nil
	})
	return captured
}

func issueTestToken(t *testing.T, d Deps) string {
	t.Helper()
	res, err := d.Store.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('alice', 'alice', 'human', ?)`, time.Now().UnixMilli())
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
	id, _ := res.LastInsertId()
	issued, err := d.Tokens.Issue(context.Background(), id, "test", time.Time{}, 0)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return issued.Token
}

func TestRepeatedBadTokensAreRateLimited(t *testing.T) {
	deps := captureDeps(t)
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	good := issueTestToken(t, <-deps)
	url := fmt.Sprintf("http://127.0.0.1:%d%s", r.running.Port, authenticatedTestPath)
	call := func(tok string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(api.HeaderAuthorization, "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	for i := range api.AuthFailureLimit {
		if resp := call("jbt_not_a_real_token"); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bad token %d: status %d", i+1, resp.StatusCode)
		}
	}
	resp := call("jbt_not_a_real_token")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("after %d bad tokens: status %d Retry-After %q", api.AuthFailureLimit, resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if resp := call(good); resp.StatusCode != http.StatusOK {
		t.Fatalf("valid token during the lockout: status %d", resp.StatusCode)
	}
}
