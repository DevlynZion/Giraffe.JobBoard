package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const triagePath = APIPrefix + "/boards/GJ/members/robot/triage"

func newMembersFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	for _, q := range []string{
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 2, 1), (1, 3, 1)`,
	} {
		if _, err := f.store.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	pipeline := write.New(f.store, time.Now)
	h, err := buildHandler(quietLogger(), Deps{
		StepUps: f.stepUps,
		Boards:  board.New(f.store, pipeline, f.stepUps),
		Tickets: ticket.New(f.store, pipeline, func() int64 { return 7000 }),
	}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func wantTriage(t *testing.T, rec *httptest.ResponseRecorder, triage bool) {
	t.Helper()
	var b struct {
		Data    board.TriageMember `json:"data"`
		ActedAs string             `json:"acted_as"`
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if b.ActedAs != "alice" || b.Data != (board.TriageMember{Board: "GJ", Account: "robot", Triage: triage}) {
		t.Errorf("answer = %+v", b)
	}
}

func TestGrantedAgentApprovesIntoReadyUntilRevoked(t *testing.T) {
	f := newMembersFixture(t)
	create := func(payload string) *httptest.ResponseRecorder {
		return f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsRobot, payload, "")
	}
	move := func(id string) *httptest.ResponseRecorder {
		return f.call(http.MethodPost, APIPrefix+"/tickets/"+id+"/move", boardsRobot, `{"to":"ready"}`, "")
	}
	refused := func(what string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "forbidden" {
			t.Errorf("%s = %d %s, want forbidden", what, rec.Code, rec.Body.String())
		}
	}
	decodeTicket(t, create(`{"title":"First"}`), http.StatusCreated)
	decodeTicket(t, create(`{"title":"Second"}`), http.StatusCreated)
	refused("approve before the grant", move("GJ-1"))

	wantTriage(t, f.admin(http.MethodPut, triagePath, ""), true)
	moved := decodeTicket(t, move("GJ-1"), http.StatusOK)
	if moved.Data.Column != "ready" || moved.Data.ApprovedBy != "robot" {
		t.Errorf("approved = %+v", moved.Data)
	}
	decodeTicket(t, create(`{"title":"Third","column":"ready","priority":"urgent"}`), http.StatusCreated)

	wantTriage(t, f.admin(http.MethodDelete, triagePath, ""), false)
	refused("approve after the revoke", move("GJ-2"))
	refused("create in ready after the revoke", create(`{"title":"Fourth","column":"ready"}`))
}

func TestTriageEndpointRefusals(t *testing.T) {
	f := newMembersFixture(t)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rec := f.call(method, triagePath, boardsRobot, "", "")
		if rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "forbidden" {
			t.Errorf("%s by an agent = %d %s", method, rec.Code, rec.Body.String())
		}
		rec = f.call(method, APIPrefix+"/boards/GJ/members/bob/triage", boardsAlice, "", "")
		if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Error.Details["field"] != "account" {
			t.Errorf("%s for a human = %d %s", method, rec.Code, rec.Body.String())
		}
		rec = f.call(method, APIPrefix+"/boards/GJ/members/nobody/triage", boardsAlice, "", "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s for nobody = %d %s", method, rec.Code, rec.Body.String())
		}
	}
	rec := f.call(http.MethodDelete, triagePath, boardsAlice, "", "")
	if rec.Code != http.StatusConflict {
		t.Errorf("revoke without a grant = %d %s", rec.Code, rec.Body.String())
	}
}

func TestTriageGrantIsReplayedByItsKey(t *testing.T) {
	f := newMembersFixture(t)
	id := f.approve(f.call(http.MethodPut, triagePath, boardsAlice, "", ""))
	headers := map[string]string{testAccountHeader: boardsAlice, HeaderIdempotencyKey: "grant-once", HeaderStepUp: id}
	for range 2 {
		wantTriage(t, do(t, f.handler, http.MethodPut, triagePath, nil, headers), true)
	}
}
func TestTriageEventHasTheNetworkSource(t *testing.T) {
	f := newMembersFixture(t)
	wantTriage(t, f.admin(http.MethodPut, triagePath, ""), true)
	var source string
	if err := f.store.Security.Reader.QueryRow(`SELECT source_ip FROM security_event WHERE event = 'triage.grant'`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != "192.0.2.1" {
		t.Errorf("source_ip = %q, want the address of the request", source)
	}
}
