package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
)

const loopbackCaller = "127.0.0.1:50000"

func newMetricsFixture(t *testing.T) (*boardsFixture, *metrics.Registry) {
	t.Helper()
	f := newBoardsFixture(t)
	registry := metrics.NewRegistry(nil)
	service := metrics.NewService(f.store, registry)
	service.Logger = quietLogger()
	routes := func(r *Router) {
		r.Get(APIPrefix+"/test/broken", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
		r.LongPoll(http.MethodPost, APIPrefix+"/test/wait", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		r.EventStream(APIPrefix+"/test/stream", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	}
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Metrics: service}, openapiFragments(), append(registered(), routes))
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f, registry
}

func (f *boardsFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.store.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *boardsFixture) from(remote, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestRequestsAreCountedByRouteClass(t *testing.T) {
	f, registry := newMetricsFixture(t)
	f.call(http.MethodGet, statusPath, boardsAlice, "", "")
	f.call(http.MethodGet, statusPath, "", "", "")
	f.call(http.MethodGet, APIPrefix+"/test/broken", boardsAlice, "", "")
	f.call(http.MethodPost, APIPrefix+"/boards", "", "{}", "")
	f.call(http.MethodPost, APIPrefix+"/test/wait", boardsRobot, "", "")
	f.call(http.MethodGet, APIPrefix+"/test/stream", boardsRobot, "", "")
	f.call(http.MethodGet, APIPrefix+"/nowhere", boardsAlice, "", "")
	f.call(http.MethodGet, "/nowhere", boardsAlice, "", "")
	want := []metrics.RequestCount{
		{Class: metrics.ClassRead, Requests: 3, ClientErrors: 1, ServerErrors: 1},
		{Class: metrics.ClassWrite, Requests: 1, ClientErrors: 1},
		{Class: metrics.ClassLongPoll, Requests: 1},
		{Class: metrics.ClassEventStream, Requests: 1},
		{Class: metrics.ClassOther, Requests: 2, ClientErrors: 2},
	}
	if got := registry.Counts().Requests; !slices.Equal(got, want) {
		t.Errorf("requests = %+v, want %+v", got, want)
	}
}

func TestMetricsAreOpenOnLoopbackAndForHumansElsewhere(t *testing.T) {
	f, _ := newMetricsFixture(t)
	for _, remote := range []string{loopbackCaller, "[::1]:50000"} {
		rec := f.from(remote, metricsPath)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != metrics.ContentType || !strings.Contains(rec.Body.String(), "\njobboard_claim_next_waiting 0\n") {
			t.Errorf("from %s = %d %s %s", remote, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
	}
	for _, c := range []struct {
		name, account string
		status        int
	}{
		{"nobody", "", http.StatusUnauthorized},
		{"agent", boardsRobot, http.StatusForbidden},
		{"human", boardsAlice, http.StatusOK},
	} {
		if rec := f.call(http.MethodGet, metricsPath, c.account, "", ""); rec.Code != c.status {
			t.Errorf("%s from another host = %d %s, want %d", c.name, rec.Code, rec.Body.String(), c.status)
		}
	}
}

func TestStatusOverHTTP(t *testing.T) {
	f, registry := newMetricsFixture(t)
	now := time.Now()
	registry.ClaimNextAnswered(20 * time.Millisecond)
	registry.ClaimNextAnswered(40 * time.Millisecond)
	registry.LostClaimRace()
	registry.StaleClaim()
	registry.Enrolled()
	registry.SignInFailed()
	f.exec("INSERT INTO backup (kind, path, started_at, finished_at, schema_version, epoch) VALUES ('manual', 'p', ?, ?, 1, 1)", now.Add(-time.Hour).UnixMilli(), now.UnixMilli())
	f.exec("INSERT INTO github_state (id, rate_limit, rate_remaining, rate_reset_at) VALUES (1, 5000, 4000, ?)", now.UnixMilli())
	f.exec("INSERT INTO api_token (account_id, token_hash, hint, created_at, last_client_version) VALUES (1, x'01', 'h', 1, '1.2.0')")
	f.exec("INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)")
	f.exec("INSERT INTO ticket (board_id, number, title, stage, rank, review_entered_at, created_at, updated_at) VALUES (1, 1, 't', 'review', 'a', ?, 1, 1)", now.Add(-2*time.Hour).UnixMilli())

	rec := f.call(http.MethodGet, statusPath, boardsAlice, "", "")
	var got struct {
		Data statusView `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	s := got.Data
	if s.Health.Status != "ok" || len(s.Health.Reasons) != 0 || s.CountingSince == "" || len(s.Requests) != 5 {
		t.Errorf("health %+v, since %q, requests %+v", s.Health, s.CountingSince, s.Requests)
	}
	if c := s.ClaimNext; c.Waiting != 0 || c.Answers != 2 || c.AverageMS != 30 || len(c.Buckets) == 0 || c.Buckets[2] != (answerBucketView{UpToMS: 25, Count: 1}) {
		t.Errorf("claim-next = %+v", c)
	}
	if s.LostClaimRaces != 1 || s.StaleClaims != (staleClaimsView{LastHour: 1, Total: 1}) || s.Enrollments != 1 || s.FailedSignIns != 1 {
		t.Errorf("counts = %+v", s)
	}
	if r := s.Review; r.Waiting != 1 || r.OldestEnteredAt == "" || r.OldestAgeSeconds < 7200 || r.OldestAgeSeconds > 7300 {
		t.Errorf("review = %+v", r)
	}
	if s.GitHub == nil || s.GitHub.Limit != 5000 || s.GitHub.Remaining != 4000 || s.GitHub.ResetAt == "" {
		t.Errorf("github = %+v", s.GitHub)
	}
	if s.LastBackup == nil || s.LastBackup.StartedAt == "" || s.LastBackup.AgeSeconds < 3600 || s.LastBackup.AgeSeconds > 3700 {
		t.Errorf("last backup = %+v", s.LastBackup)
	}
	if want := []clientVersionView{{Version: "1.2.0", Tokens: 1}}; !slices.Equal(s.ClientVersions, want) {
		t.Errorf("client versions = %+v", s.ClientVersions)
	}
	for account, status := range map[string]int{boardsRobot: http.StatusForbidden, "": http.StatusUnauthorized} {
		if rec := f.call(http.MethodGet, statusPath, account, "", ""); rec.Code != status {
			t.Errorf("account %q = %d, want %d", account, rec.Code, status)
		}
	}
}

func TestHealthzReportsDegradedWithTheReason(t *testing.T) {
	f, _ := newMetricsFixture(t)
	rec := f.from(loopbackCaller, "/healthz")
	if want := `{"status":"degraded","reasons":["backup_overdue"]}`; rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("healthz = %d %s, want 200 %s", rec.Code, rec.Body.String(), want)
	}
	f.exec("UPDATE instance SET created_at = ?", time.Now().UnixMilli())
	if rec := f.from(loopbackCaller, "/healthz"); strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Errorf("healthz of a new instance = %s", rec.Body.String())
	}
}

func TestMeasuresWithoutServiceAreInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, path := range []string{metricsPath, statusPath} {
		if rec := do(t, h, http.MethodGet, path, nil, nil); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s = %d, want 500", path, rec.Code)
		}
	}
}
