package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type stepUpFixture struct {
	t       *testing.T
	store   *store.Store
	svc     *stepup.Service
	handler *Handler
}

func newStepUpFixture(t *testing.T, wait time.Duration) *stepUpFixture {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &stepUpFixture{t: t, store: s, svc: stepup.New(s)}
	for _, q := range []string{
		`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`,
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'mallory', 'mallory', 'human', 1)`,
	} {
		f.exec(q)
	}
	f.svc.BaseURL = "http://127.0.0.1:7420"
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.svc, StepUpWait: wait}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = headerAuthenticator{}
	f.handler = h
	return f
}

func (f *stepUpFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.store.Task.Writer.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *stepUpFixture) request() string {
	f.t.Helper()
	id, _, err := f.svc.Request(context.Background(), auth.Principal{AccountID: 1, Kind: auth.KindHuman}, "clearout.run", map[string]any{"board": "GJ"}, "Clear out board GJ")
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *stepUpFixture) session() int64 {
	f.t.Helper()
	now := time.Now()
	res, err := f.store.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 1, ?, ?, ?)`,
		now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *stepUpFixture) get(id string, account int64) *httptest.ResponseRecorder {
	return do(f.t, f.handler, http.MethodGet, APIPrefix+"/step-ups/"+id, nil, map[string]string{testAccountHeader: strconv.FormatInt(account, 10)})
}

type stepUpBody struct {
	Data stepUpView `json:"data"`
}

func decodeStepUp(t *testing.T, rec *httptest.ResponseRecorder) stepUpView {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var b stepUpBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b.Data
}

func TestStepUpLongPollReturnsOnApproval(t *testing.T) {
	f := newStepUpFixture(t, time.Minute)
	id := f.request()
	session := f.session()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.get(id, 1) }()
	time.Sleep(50 * time.Millisecond)
	if err := f.svc.Approve(context.Background(), id, session); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-done:
		v := decodeStepUp(t, rec)
		if v.ID != id || v.Status != "approved" || v.Action != "clearout.run" || string(v.Params) != `{"board":"GJ"}` || v.Description != "Clear out board GJ" || v.DecidedAt == "" || v.URL != "http://127.0.0.1:7420/step-up/"+id {
			t.Errorf("step-up = %+v", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the long poll did not return after the approval")
	}
}

func TestStepUpLongPollAnswersPendingAfterTheWait(t *testing.T) {
	f := newStepUpFixture(t, 30*time.Millisecond)
	id := f.request()
	if v := decodeStepUp(t, f.get(id, 1)); v.Status != "pending" || v.DecidedAt != "" {
		t.Errorf("step-up = %+v, want pending", v)
	}
}

func TestStepUpIsHiddenFromOtherAccounts(t *testing.T) {
	f := newStepUpFixture(t, time.Minute)
	id := f.request()
	rec := f.get(id, 2)
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Error.Code != "not_found" {
		t.Errorf("other account got %d %s, want not_found", rec.Code, rec.Body.String())
	}
	rec = f.get("NOSUCHSTEPUP", 1)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown step-up got %d, want 404", rec.Code)
	}
}

func TestStepUpRequiredCarriesIDAndURL(t *testing.T) {
	f := newStepUpFixture(t, time.Minute)
	admin := func(r *Router) {
		r.Post(APIPrefix+"/test/admin", func(w http.ResponseWriter, req *http.Request) {
			p, _ := auth.PrincipalFrom(req.Context())
			if StepUpID(req) == "" {
				WriteError(w, req, f.svc.Demand(req.Context(), p, "clearout.run", map[string]any{"board": "GJ"}, "Clear out board GJ"))
				return
			}
			WriteData(w, http.StatusOK, StepUpID(req))
		})
	}
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.svc}, openapiFragments(), append(registered(), admin))
	if err != nil {
		t.Fatal(err)
	}
	h.authn = headerAuthenticator{}
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/admin", body(`{}`), withKey(testAccountHeader, "1"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	e := decodeErr(t, rec)
	id, _ := e.Error.Details["step_up_id"].(string)
	if e.Error.Code != "step_up_required" || id == "" || e.Error.Details["url"] != "http://127.0.0.1:7420/step-up/"+id {
		t.Errorf("error = %+v", e.Error)
	}
	rec = do(t, h, http.MethodPost, APIPrefix+"/test/admin", body(`{}`), withKey(testAccountHeader, "1", HeaderStepUp, " "+id+" "))
	if rec.Code != http.StatusOK {
		t.Errorf("with the header: %d %s", rec.Code, rec.Body.String())
	}
}

func TestStepUpsWithoutServiceIsInternal(t *testing.T) {
	h, err := buildHandler(quietLogger(), Deps{}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = headerAuthenticator{}
	rec := do(t, h, http.MethodGet, APIPrefix+"/step-ups/X", nil, map[string]string{testAccountHeader: "1"})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestStepUpRouteIsALongPoll(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, rt := range h.Routes() {
		if rt.Pattern == APIPrefix+"/step-ups/{id}" {
			if rt.Method != http.MethodGet || rt.WriteTimeout != LongPollWriteTimeout || !rt.NeedsAuth() {
				t.Errorf("route = %+v", rt)
			}
			return
		}
	}
	t.Fatal("GET /api/v1/step-ups/{id} is not registered")
}
