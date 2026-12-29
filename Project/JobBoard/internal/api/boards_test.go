package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const (
	boardsAlice = "1"
	boardsBob   = "2"
	boardsRobot = "3"
)

type boardsFixture struct {
	t       *testing.T
	store   *store.Store
	stepUps *stepup.Service
	boards  *board.Service
	handler *Handler
	keys    int
}

func newBoardsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &boardsFixture{t: t, store: s, stepUps: stepup.New(s)}
	for _, q := range []string{
		`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`,
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'bob', 'bob', 'human', 1), (3, 'robot', 'robot', 'agent', 1)`,
	} {
		if _, err := s.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	f.stepUps.BaseURL = "http://127.0.0.1:7420"
	f.boards = board.New(s, write.New(s, time.Now), f.stepUps)
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Boards: f.boards}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func (f *boardsFixture) call(method, path, account, payload, stepUp string) *httptest.ResponseRecorder {
	f.t.Helper()
	headers := map[string]string{testAccountHeader: account}
	if method != http.MethodGet {
		f.keys++
		headers[HeaderIdempotencyKey] = "key-" + strconv.Itoa(f.keys)
		headers["Content-Type"] = "application/json"
	}
	if stepUp != "" {
		headers[HeaderStepUp] = stepUp
	}
	var b = body(payload)
	if payload == "" {
		b = nil
	}
	return do(f.t, f.handler, method, path, b, headers)
}

func (f *boardsFixture) approve(rec *httptest.ResponseRecorder) string {
	f.t.Helper()
	if rec.Code != http.StatusForbidden {
		f.t.Fatalf("status = %d, body %s, want step_up_required", rec.Code, rec.Body.String())
	}
	e := decodeErr(f.t, rec)
	id, _ := e.Error.Details["step_up_id"].(string)
	if e.Error.Code != "step_up_required" || id == "" {
		f.t.Fatalf("error = %+v", e.Error)
	}
	now := time.Now()
	res, err := f.store.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), (SELECT epoch FROM instance), ?, ?, ?)`,
		now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), id, session); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *boardsFixture) admin(method, path, payload string) *httptest.ResponseRecorder {
	f.t.Helper()
	id := f.approve(f.call(method, path, boardsAlice, payload, ""))
	return f.call(method, path, boardsAlice, payload, id)
}

type boardBody struct {
	Data    boardView `json:"data"`
	ActedAs string    `json:"acted_as"`
}

type boardsBody struct {
	Data []boardView `json:"data"`
}

func decodeBoard(t *testing.T, rec *httptest.ResponseRecorder, status int) boardBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b boardBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *boardsFixture) list(account, query string) []boardView {
	f.t.Helper()
	rec := f.call(http.MethodGet, APIPrefix+"/boards"+query, account, "", "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("list status = %d, body %s", rec.Code, rec.Body.String())
	}
	var b boardsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		f.t.Fatal(err)
	}
	return b.Data
}

func TestCreateBoardNeedsStepUpThenCreates(t *testing.T) {
	f := newBoardsFixture(t)
	rec := f.admin(http.MethodPost, APIPrefix+"/boards", `{"key":"GJB","name":"Giraffe JobBoard"}`)
	b := decodeBoard(t, rec, http.StatusCreated)
	if b.ActedAs != "alice" || b.Data.Key != "GJB" || b.Data.Name != "Giraffe JobBoard" || b.Data.DefaultBranch != "main" || !b.Data.KeyEditable || b.Data.Archived || b.Data.CreatedAt == "" {
		t.Errorf("created = %+v", b)
	}
	got := decodeBoard(t, f.call(http.MethodGet, APIPrefix+"/boards/GJB", boardsBob, "", ""), http.StatusOK)
	if got.Data.Key != "GJB" {
		t.Errorf("get = %+v", got)
	}
}

func TestCreateBoardRefusals(t *testing.T) {
	f := newBoardsFixture(t)
	rec := f.call(http.MethodPost, APIPrefix+"/boards", boardsRobot, `{"key":"GJ","name":"Board"}`, "")
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "forbidden" {
		t.Errorf("agent create = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.call(http.MethodPost, APIPrefix+"/boards", boardsAlice, `{"key":"gj","name":"Board"}`, "")
	if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Error.Details["field"] != "key" {
		t.Errorf("bad key = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.call(http.MethodPost, APIPrefix+"/boards", boardsAlice, `{"key":`, "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad json = %d", rec.Code)
	}
	rec = f.call(http.MethodPost, APIPrefix+"/boards", boardsAlice, `{"key":"GJ","name":"Board"}`, "NOSUCHSTEPUP")
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "step_up_required" {
		t.Errorf("unknown step-up = %d %s", rec.Code, rec.Body.String())
	}
}

func TestBoardsAreVisibleToMembersOnly(t *testing.T) {
	f := newBoardsFixture(t)
	decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards", `{"key":"GJ","name":"Board"}`), http.StatusCreated)
	if got := f.list(boardsBob, ""); len(got) != 1 || got[0].Key != "GJ" {
		t.Errorf("human list = %+v", got)
	}
	if got := f.list(boardsRobot, ""); len(got) != 0 {
		t.Errorf("non-member list = %+v", got)
	}
	if strings.Contains(f.call(http.MethodGet, APIPrefix+"/boards/GJ", boardsBob, "", "").Body.String(), "repository") {
		t.Error("a board without a linked repository names one")
	}
	if _, err := f.store.Task.Writer.Exec(`UPDATE board SET repo_owner = 'Zoo', repo_name = 'Giraffe' WHERE key = 'GJ'`); err != nil {
		t.Fatal(err)
	}
	if got := f.list(boardsBob, ""); len(got) != 1 || got[0].Repository != "Zoo/Giraffe" {
		t.Errorf("linked board = %+v", got)
	}
	archived := decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards/GJ/archive", ""), http.StatusOK)
	if archived.Data.Repository != "Zoo/Giraffe" {
		t.Errorf("changed board = %+v", archived.Data)
	}
	rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ", boardsRobot, "", "")
	if rec.Code != http.StatusNotFound {
		t.Errorf("non-member get = %d", rec.Code)
	}
	rec = f.call(http.MethodGet, APIPrefix+"/boards?archived=maybe", boardsBob, "", "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad archived = %d", rec.Code)
	}
}

func TestUpdateArchiveAndRestoreBoard(t *testing.T) {
	f := newBoardsFixture(t)
	decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards", `{"key":"GJ","name":"Board"}`), http.StatusCreated)
	b := decodeBoard(t, f.admin(http.MethodPatch, APIPrefix+"/boards/GJ", `{"key":"GJB","default_branch":"trunk"}`), http.StatusOK)
	if b.Data.Key != "GJB" || b.Data.DefaultBranch != "trunk" || b.Data.Name != "Board" {
		t.Errorf("updated = %+v", b)
	}
	b = decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards/GJB/archive", ""), http.StatusOK)
	if !b.Data.Archived || b.Data.ArchivedAt == "" {
		t.Errorf("archived = %+v", b)
	}
	if got := f.list(boardsBob, ""); len(got) != 0 {
		t.Errorf("active list = %+v", got)
	}
	if got := f.list(boardsBob, "?archived=true"); len(got) != 1 || got[0].Key != "GJB" {
		t.Errorf("archived list = %+v", got)
	}
	rec := f.call(http.MethodPost, APIPrefix+"/boards/GJB/archive", boardsAlice, "", "")
	if rec.Code != http.StatusConflict {
		t.Errorf("archive twice = %d %s", rec.Code, rec.Body.String())
	}
	b = decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards/GJB/restore", ""), http.StatusOK)
	if b.Data.Archived || b.Data.ArchivedAt != "" {
		t.Errorf("restored = %+v", b)
	}
	if _, err := f.store.Task.Writer.Exec(`UPDATE board SET next_ticket_number = 2`); err != nil {
		t.Fatal(err)
	}
	rec = f.call(http.MethodPatch, APIPrefix+"/boards/GJB", boardsAlice, `{"key":"XY"}`, "")
	if rec.Code != http.StatusConflict {
		t.Errorf("key change after a ticket = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBoard(t, f.call(http.MethodGet, APIPrefix+"/boards/GJB", boardsAlice, "", ""), http.StatusOK)
	if got.Data.KeyEditable {
		t.Error("key_editable after a ticket")
	}
}

func TestBoardsWithoutServiceIsInternal(t *testing.T) {
	h, err := buildHandler(quietLogger(), Deps{}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = headerAuthenticator{}
	rec := do(t, h, http.MethodGet, APIPrefix+"/boards", nil, map[string]string{testAccountHeader: boardsAlice})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

type boardsAuthenticator struct{}

func (boardsAuthenticator) Authenticate(r *http.Request) (auth.Principal, error) {
	switch r.Header.Get(testAccountHeader) {
	case boardsAlice:
		return auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}, nil
	case boardsBob:
		return auth.Principal{AccountID: 2, Kind: auth.KindHuman, Name: "bob", Scope: auth.ScopeFull}, nil
	case boardsRobot:
		return auth.Principal{AccountID: 3, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}, nil
	}
	return auth.Principal{}, errs.ErrIdentityNotResolved
}
