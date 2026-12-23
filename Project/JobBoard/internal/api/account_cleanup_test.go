package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newCleanUpFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	itime := func() int64 { return (14 * 24 * time.Hour).Milliseconds() }
	idle := account.NewIdle(f.store, write.New(f.store, time.Now), f.stepUps, itime)
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, IdleAgents: idle}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	if _, err := f.store.Task.Writer.Exec(`UPDATE account SET last_active_itime = 0, last_active_at = 1000`); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCleanUpPreviewThenCleanUpOverHTTP(t *testing.T) {
	f := newCleanUpFixture(t)
	rec := f.call(http.MethodGet, cleanUpPreviewPath, boardsAlice, "", "")
	want := `{"data":{"accounts":[{"id":3,"name":"robot","created_at":"1970-01-01T00:00:00.001Z","last_active_at":"1970-01-01T00:00:01Z"}],"reason":"unused for 14 days","more":false}}`
	if rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
		t.Errorf("preview: status %d, body %s, want %s", rec.Code, rec.Body.String(), want)
	}
	rec = f.admin(http.MethodPost, cleanUpPath, `{"account_ids":[3,2]}`)
	want = `{"data":{"disabled":[{"id":3,"name":"robot"}],"skipped":[2],"reason":"unused for 14 days"},"acted_as":"alice"}`
	if rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
		t.Errorf("clean-up: status %d, body %s, want %s", rec.Code, rec.Body.String(), want)
	}
	err := f.store.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		if err != nil {
			return err
		}
		last := events[len(events)-1]
		if last.Event != account.EventDisable || last.AccountName != "robot" || last.SourceIP == "" || last.Interface != "api" {
			t.Errorf("security event = %+v", last)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = f.call(http.MethodGet, cleanUpPreviewPath, boardsAlice, "", "")
	if want := `{"data":{"accounts":[],"reason":"unused for 14 days","more":false}}`; rec.Body.String() != want+"\n" {
		t.Errorf("preview after the clean-up = %s", rec.Body.String())
	}
}

func TestCleanUpRefusalsOverHTTP(t *testing.T) {
	f := newCleanUpFixture(t)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
	}{
		{"agent previews", http.MethodGet, cleanUpPreviewPath, boardsRobot, "", http.StatusForbidden},
		{"agent cleans up", http.MethodPost, cleanUpPath, boardsRobot, `{"account_ids":[3]}`, http.StatusForbidden},
		{"no caller", http.MethodGet, cleanUpPreviewPath, "", "", http.StatusUnauthorized},
		{"no IDs", http.MethodPost, cleanUpPath, boardsAlice, `{}`, http.StatusBadRequest},
		{"bad JSON", http.MethodPost, cleanUpPath, boardsAlice, `{`, http.StatusBadRequest},
		{"only a human", http.MethodPost, cleanUpPath, boardsAlice, `{"account_ids":[2]}`, http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, c.path, c.account, c.payload, "")
			if rec.Code != c.status || decodeErr(t, rec).Error.Code == "step_up_required" {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestCleanUpWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, cleanUpPreviewPath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
