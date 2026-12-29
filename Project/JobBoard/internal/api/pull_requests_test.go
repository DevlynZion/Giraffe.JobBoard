package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/pullrequest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

type fixedPullRequests struct {
	err error
}

func (p fixedPullRequests) PullRequests(_ context.Context, _ int64, _, _ string, numbers []int64) ([]github.PullRequestAnswer, error) {
	var out []github.PullRequestAnswer
	for _, number := range numbers {
		out = append(out, github.PullRequestAnswer{PullRequest: github.PullRequest{Number: number, State: "open", Checks: "success", HeadRef: "feat/x", BaseRef: "main", FromFork: true}})
	}
	return out, p.err
}

func TestSyncPullRequestsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	path := APIPrefix + "/tickets/GJ-1/pr-sync"
	if rec := f.call(http.MethodPost, path, boardsAlice, ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("without the service = %d", rec.Code)
	}
	pipeline := write.New(f.store, time.Now)
	pulls := pullrequest.New(f.store, pipeline)
	h, err := buildHandler(quietLogger(), Deps{Tickets: ticket.New(f.store, pipeline, nil), PullRequests: pulls}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	decodeLink(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsAlice, `{"kind":"pr","value":"https://github.com/Zoo/Giraffe/pull/12"}`))
	decodeLink(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsAlice, `{"kind":"pr","value":"https://github.com/o/r/pull/1"}`))
	if rec := f.call(http.MethodPost, path, boardsAlice, ""); rec.Code != http.StatusConflict {
		t.Errorf("board not linked = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := f.store.Task.Writer.Exec(`UPDATE board SET repo_host = 'github.com', repo_owner = 'Zoo', repo_name = 'Giraffe', repo_github_id = 77`); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodPost, path, boardsBob, ""); rec.Code != http.StatusNotFound {
		t.Errorf("not a member = %d %s", rec.Code, rec.Body.String())
	}
	decode := func(body []byte) pullRequestSyncView {
		t.Helper()
		var out struct {
			Data    pullRequestSyncView `json:"data"`
			ActedAs string              `json:"acted_as"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.ActedAs != "robot" {
			t.Fatalf("%s: %v", body, err)
		}
		return out.Data
	}
	ask := func() pullRequestSyncView {
		t.Helper()
		rec := do(t, h, http.MethodPost, path, nil, map[string]string{testAccountHeader: boardsRobot, HeaderIdempotencyKey: "same-key"})
		if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"synced_at":`) != 2 {
			t.Fatalf("= %d %s, want synced_at for every pull request", rec.Code, rec.Body.String())
		}
		return decode(rec.Body.Bytes())
	}
	pulls.GitHub = fixedPullRequests{err: &github.StatusError{Status: http.StatusBadGateway}}
	failed := ask()
	if p := failed.PullRequests[0]; failed.Outcome != "failed" || p.SyncedAt != nil || p.AgeSeconds != nil || !strings.Contains(p.LastError, "502") || failed.NextSyncAt == "" {
		t.Errorf("failed = %+v", failed)
	}
	pulls.GitHub = fixedPullRequests{}
	pulls.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	got := ask()
	if p := got.PullRequests[0]; got.Ticket != "GJ-1" || got.Outcome != "synced" || p.State != "open" || p.Checks != "success" || p.HeadRef != "feat/x" || p.BaseRef != "main" ||
		!p.HeadFromFork || p.SyncedAt == nil || p.AgeSeconds == nil || !p.InRepository || p.LastError != "" {
		t.Errorf("synced = %+v", got)
	}
	if other := got.PullRequests[1]; other.InRepository || other.SyncedAt != nil || other.State != "" {
		t.Errorf("another repository = %+v", other)
	}
	if again := ask(); again.Outcome != "cached" || again.NextSyncAt == "" {
		t.Errorf("again = %+v", again)
	}
}

func TestWaitForPullRequestsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	path := APIPrefix + "/tickets/GJ-1/pr-wait"
	if rec := f.call(http.MethodPost, path, boardsAlice, ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("without the service = %d", rec.Code)
	}
	pipeline := write.New(f.store, time.Now)
	pulls := pullrequest.New(f.store, pipeline)
	pulls.GitHub = fixedPullRequests{}
	h, err := buildHandler(quietLogger(), Deps{Tickets: ticket.New(f.store, pipeline, nil), PullRequests: pulls}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	decodeLink(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsAlice, `{"kind":"pr","value":"https://github.com/Zoo/Giraffe/pull/12"}`))
	if rec := f.call(http.MethodPost, path, boardsRobot, ""); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"code":"github_unavailable"`) || !strings.Contains(rec.Body.String(), `"fallback_interval_s":60`) {
		t.Errorf("with the gateway off = %d %s", rec.Code, rec.Body.String())
	}
	for _, q := range []string{
		`UPDATE board SET repo_host = 'github.com', repo_owner = 'Zoo', repo_name = 'Giraffe', repo_github_id = 77`,
		`INSERT INTO instance_setting (key, value, updated_at) VALUES ('github_gateway_mode', '"polling"', 1)`,
	} {
		if _, err := f.store.Task.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(body string) pullRequestWaitView {
		t.Helper()
		rec := f.call(http.MethodPost, path, boardsRobot, body)
		var out struct {
			Data    pullRequestWaitView `json:"data"`
			ActedAs string              `json:"acted_as"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || out.ActedAs != "robot" {
			t.Fatalf("%s = %d %s, %v", body, rec.Code, rec.Body.String(), err)
		}
		return out.Data
	}
	first := ask("")
	if first.Ticket != "GJ-1" || first.Changed || first.Since == "" || len(first.PullRequests) != 1 {
		t.Errorf("without a body = %+v", first)
	}
	if got := ask(`{"wait_ms":1,"since":"` + first.Since + `"}`); got.Changed || got.Since != first.Since {
		t.Errorf("after the timeout = %+v", got)
	}
	if got := ask(`{"wait_ms":600000,"since":"0"}`); !got.Changed || got.Since != first.Since {
		t.Errorf("another since = %+v", got)
	}
	for _, body := range []string{`{"wait_ms":-1}`, `{"wait_ms":600001}`, `{"wait_ms":9223372036854775807}`, `{"wait_ms":-9223372036854775808}`} {
		if rec := f.call(http.MethodPost, path, boardsRobot, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "wait_ms") {
			t.Errorf("%s = %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestWaitForPullRequestsIsALongPoll(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, rt := range h.Routes() {
		if rt.Pattern == APIPrefix+"/tickets/{id}/pr-wait" && (rt.Method != http.MethodPost || rt.WriteTimeout != LongPollWriteTimeout || !rt.NeedsAuth()) {
			t.Errorf("route = %+v", rt)
		}
	}
}

func TestAllowPullRequestSyncPerAccount(t *testing.T) {
	c := newFakeClock()
	l := limiterAt(c, SoloRateLimits())
	for range syncsPerMinute {
		if err := l.AllowPullRequestSync(1); err != nil {
			t.Fatal(err)
		}
	}
	if wait := retryAfter(t, l.AllowPullRequestSync(1)); wait > 6*time.Second+time.Millisecond {
		t.Errorf("retry after %v", wait)
	}
	if err := l.AllowPullRequestSync(2); err != nil {
		t.Errorf("another account: %v", err)
	}
	c.advance(6*time.Second + time.Millisecond)
	if err := l.AllowPullRequestSync(1); err != nil {
		t.Errorf("after the wait: %v", err)
	}
}
