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

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/review"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type ticketsFixture struct {
	t       *testing.T
	store   *store.Store
	stepUps *stepup.Service
	handler *Handler
	waiters *events.Waiters
	keys    int
}

func newTicketsFixture(t *testing.T) *ticketsFixture {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, q := range []string{
		`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`,
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'bob', 'bob', 'human', 1), (3, 'robot', 'robot', 'agent', 1)`,
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 3, 1)`,
	} {
		if _, err := s.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	pipeline, itime := write.New(s, time.Now), func() int64 { return 7000 }
	tickets, stepUps := ticket.New(s, pipeline, itime), stepup.New(s)
	waiters := events.NewWaiters(s, quietLogger())
	waiters.Attach(pipeline)
	claims := claim.New(s, pipeline, tickets, itime)
	claims.WaitWith(waiters)
	h, err := buildHandler(quietLogger(), Deps{Tickets: tickets, Claims: claims, Reviews: review.New(claims), AgentSessions: claim.NewSessions(s, pipeline, itime), Epics: epic.New(s, pipeline, tickets, stepUps)}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	return &ticketsFixture{t: t, store: s, stepUps: stepUps, handler: h, waiters: waiters}
}

func (f *ticketsFixture) call(method, path, account, payload string) *httptest.ResponseRecorder {
	f.t.Helper()
	headers := map[string]string{testAccountHeader: account}
	if method != http.MethodGet {
		f.keys++
		headers[HeaderIdempotencyKey] = "ticket-key-" + strconv.Itoa(f.keys)
		headers["Content-Type"] = "application/json"
	}
	var b = body(payload)
	if payload == "" {
		b = nil
	}
	return do(f.t, f.handler, method, path, b, headers)
}

type ticketBody struct {
	Data    ticketView `json:"data"`
	ActedAs string     `json:"acted_as"`
}

func decodeTicket(t *testing.T, rec *httptest.ResponseRecorder, status int) ticketBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b ticketBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCreateAndShowTicket(t *testing.T) {
	f := newTicketsFixture(t)
	rec := f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Login form","description":"Use **passkeys**.","priority":"high","column":"ready"}`)
	created := decodeTicket(t, rec, http.StatusCreated)
	c := created.Data
	if created.ActedAs != "alice" || c.ID != "GJ-1" || c.Board != "GJ" || c.Number != 1 || c.Title != "Login form" || c.Description != "Use **passkeys**." {
		t.Errorf("created = %+v", created)
	}
	if c.Column != "ready" || c.Priority != "high" || c.ApprovedBy != "alice" || c.ApprovedAt == "" || c.CreatedBy != "alice" || c.Revision != 1 || c.BaseBranch != "main" {
		t.Errorf("created fields = %+v", c)
	}
	if c.Labels == nil || c.Links == nil || c.BlockedBy == nil || c.Blocks == nil || c.Blocked {
		t.Errorf("lists = %+v", c)
	}
	shown := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/gj-1", boardsRobot, ""), http.StatusOK)
	if shown.Data.ID != "GJ-1" || shown.Data.Title != "Login form" || shown.Data.CreatedAt != c.CreatedAt {
		t.Errorf("shown = %+v", shown.Data)
	}
	var raw map[string]any
	rec = f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsAlice, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	data, _ := raw["data"].(map[string]any)
	for _, key := range []string{"claim", "epic", "ai_agent", "done_at", "closed_at"} {
		if _, ok := data[key]; ok {
			t.Errorf("unset %s is in the response", key)
		}
	}
	second := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/gj/tickets", boardsRobot, `{"title":"Agent ticket"}`), http.StatusCreated)
	if second.Data.ID != "GJ-2" || second.Data.Column != "backlog" || second.Data.Priority != "medium" || second.ActedAs != "robot" {
		t.Errorf("second = %+v", second)
	}
}

func TestCreateTicketRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	cases := []struct {
		name, account, path, payload string
		status                       int
		code                         string
	}{
		{"agent into ready", boardsRobot, "/boards/GJ/tickets", `{"title":"T","column":"ready"}`, http.StatusForbidden, "forbidden"},
		{"agent urgent", boardsRobot, "/boards/GJ/tickets", `{"title":"T","priority":"urgent"}`, http.StatusForbidden, "forbidden"},
		{"secret", boardsAlice, "/boards/GJ/tickets", `{"title":"T","description":"token: ghp_` + strings.Repeat("aB3", 12) + `"}`, http.StatusUnprocessableEntity, "possible_secret"},
		{"empty title", boardsAlice, "/boards/GJ/tickets", `{"title":""}`, http.StatusBadRequest, "invalid_input"},
		{"long title", boardsAlice, "/boards/GJ/tickets", `{"title":"` + strings.Repeat("x", 201) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"not a member", boardsBob, "/boards/GJ/tickets", `{"title":"T"}`, http.StatusNotFound, "not_found"},
		{"bad json", boardsAlice, "/boards/GJ/tickets", `{"title":`, http.StatusBadRequest, "invalid_input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(http.MethodPost, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
	rec := f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T","description":"token: ghp_`+strings.Repeat("aB3", 12)+`","confirm_possible_secret":true}`)
	if got := decodeTicket(t, rec, http.StatusCreated); got.Data.ID != "GJ-1" {
		t.Errorf("confirmed secret = %+v", got.Data)
	}
}

func TestShowTicketRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	for path, status := range map[string]int{
		"/tickets/GJ-2":  http.StatusNotFound,
		"/tickets/GJ-x":  http.StatusBadRequest,
		"/tickets/42":    http.StatusBadRequest,
		"/tickets/NO-1":  http.StatusNotFound,
		"/tickets/GJ-01": http.StatusBadRequest,
	} {
		if rec := f.call(http.MethodGet, APIPrefix+path, boardsAlice, ""); rec.Code != status {
			t.Errorf("%s = %d, want %d", path, rec.Code, status)
		}
	}
	if rec := f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsBob, ""); rec.Code != http.StatusNotFound {
		t.Errorf("non-member show = %d", rec.Code)
	}
}

func TestTicketsWithoutServiceIsInternal(t *testing.T) {
	h, err := buildHandler(quietLogger(), Deps{}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = headerAuthenticator{}
	rec := do(t, h, http.MethodGet, APIPrefix+"/tickets/GJ-1", nil, map[string]string{testAccountHeader: boardsAlice})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestEditTicket(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Login form","column":"ready"}`), http.StatusCreated)
	edited := decodeTicket(t, f.call(http.MethodPatch, APIPrefix+"/tickets/GJ-1", boardsAlice, `{"revision":1,"title":"Login page","priority":"high","assignee":"robot","base_branch":"develop"}`), http.StatusOK)
	e := edited.Data
	if edited.ActedAs != "alice" || e.Title != "Login page" || e.Priority != "high" || e.Assignee != "robot" || e.BaseBranch != "develop" || e.BaseBranchSource != "manual" || e.Revision != 2 || e.Column != "ready" {
		t.Errorf("edited = %+v", edited)
	}
	rec := f.call(http.MethodPatch, APIPrefix+"/tickets/GJ-1", boardsRobot, `{"revision":1,"description":"stale"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale edit = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := decodeErr(t, rec); got.Error.Code != "conflict" || got.Error.Details["revision"] != float64(2) {
		t.Errorf("stale edit error = %+v", got.Error)
	}
	moved := decodeTicket(t, f.call(http.MethodPatch, APIPrefix+"/tickets/gj-1", boardsRobot, `{"revision":2,"description":"More detail"}`), http.StatusOK)
	if moved.Data.Column != "backlog" || moved.Data.Description != "More detail" || moved.Data.Revision != 3 {
		t.Errorf("agent edit of a ready ticket = %+v", moved.Data)
	}
	for _, c := range []struct {
		name, account, payload string
		status                 int
		code                   string
	}{
		{"agent raises priority", boardsRobot, `{"priority":"urgent"}`, http.StatusForbidden, "forbidden"},
		{"agent sets branch", boardsRobot, `{"branch":"feat/x"}`, http.StatusForbidden, "forbidden"},
		{"bad branch", boardsAlice, `{"branch":"bad name"}`, http.StatusBadRequest, "invalid_input"},
		{"unknown agent", boardsAlice, `{"ai_agent":"hal"}`, http.StatusBadRequest, "invalid_input"},
		{"nothing", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"unknown field", boardsAlice, `{"colour":"red"}`, http.StatusBadRequest, "invalid_input"},
		{"not a member", boardsBob, `{"priority":"low"}`, http.StatusNotFound, "not_found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(http.MethodPatch, APIPrefix+"/tickets/GJ-1", c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}

func TestMoveTicket(t *testing.T) {
	f := newTicketsFixture(t)
	for _, title := range []string{"A", "B", "C"} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"`+title+`"}`), http.StatusCreated)
	}
	ranks := map[string]string{}
	for _, id := range []string{"GJ-1", "GJ-2"} {
		moved := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/"+id+"/move", boardsAlice, `{"to":"ready"}`), http.StatusOK)
		if moved.ActedAs != "alice" || moved.Data.Column != "ready" || moved.Data.ApprovedBy != "alice" || moved.Data.ApprovedAt == "" {
			t.Fatalf("moved = %+v", moved)
		}
		ranks[id] = moved.Data.Rank
	}
	placed := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-3/move", boardsAlice, `{"to":"ready","position":{"before":"GJ-2"}}`), http.StatusOK)
	if r := placed.Data.Rank; r <= ranks["GJ-1"] || r >= ranks["GJ-2"] {
		t.Errorf("rank %q is not between %q and %q", r, ranks["GJ-1"], ranks["GJ-2"])
	}
	top := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/move", boardsRobot, `{"to":"ready","position":{"top":true}}`), http.StatusOK)
	if top.Data.Rank >= ranks["GJ-1"] {
		t.Errorf("top rank %q is not before %q", top.Data.Rank, ranks["GJ-1"])
	}
	done := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/move", boardsRobot, `{"to":"done"}`), http.StatusOK)
	if done.Data.Column != "done" || done.Data.DoneAt == "" {
		t.Errorf("done = %+v", done.Data)
	}
	back := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/move", boardsRobot, `{"to":"backlog"}`), http.StatusOK)
	if back.Data.Column != "backlog" || back.Data.DoneAt != "" {
		t.Errorf("back = %+v", back.Data)
	}
}

func TestMoveTicketRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"A"}`), http.StatusCreated)
	cases := []struct {
		name, account, payload string
		status                 int
		code                   string
	}{
		{"agent into ready", boardsRobot, `{"to":"ready"}`, http.StatusForbidden, "forbidden"},
		{"into in progress", boardsAlice, `{"to":"in_progress"}`, http.StatusBadRequest, "invalid_input"},
		{"no column", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"empty position", boardsAlice, `{"to":"done","position":{}}`, http.StatusBadRequest, "invalid_input"},
		{"bad json", boardsAlice, `{"to":`, http.StatusBadRequest, "invalid_input"},
		{"not a member", boardsBob, `{"to":"done"}`, http.StatusNotFound, "not_found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/move", c.account, c.payload)
			if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"code":"`+c.code+`"`) {
				t.Fatalf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
