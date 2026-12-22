package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type archiveBody struct {
	Data       []archivedTicketView `json:"data"`
	NextCursor string               `json:"next_cursor"`
}

func (f *ticketsFixture) archive(query string) archiveBody {
	f.t.Helper()
	rec := f.call(http.MethodGet, APIPrefix+"/boards/gj/archive"+query, boardsRobot, "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("archive%s = %d %s", query, rec.Code, rec.Body.String())
	}
	var b archiveBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		f.t.Fatal(err)
	}
	return b
}

func TestCloseReopenAndArchiveOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	for _, title := range []string{"A", "B"} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"`+title+`"}`), http.StatusCreated)
	}
	if rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ/archive", boardsAlice, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"data":[]}` {
		t.Errorf("empty archive = %d %s", rec.Code, rec.Body.String())
	}
	closed := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/close", boardsRobot, `{"reason":"duplicate"}`), http.StatusOK)
	if c := closed.Data; closed.ActedAs != "robot" || !c.Closed || c.CloseReason != "duplicate" || c.ClosedBy != "robot" || c.ClosedAt == "" || c.Column != "backlog" {
		t.Errorf("closed = %+v", closed)
	}
	if c := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/close", boardsAlice, ""), http.StatusOK); !c.Data.Closed || c.Data.CloseReason != "" {
		t.Errorf("closed without a body = %+v", c.Data)
	}
	first := f.archive("?limit=1")
	if len(first.Data) != 1 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	second := f.archive("?limit=1&cursor=" + first.NextCursor)
	if len(second.Data) != 1 || second.NextCursor != "" || first.Data[0].ID == second.Data[0].ID {
		t.Fatalf("second page = %+v after %+v", second, first)
	}
	for _, a := range append(first.Data, second.Data...) {
		if a.ID == "GJ-1" && (a.Title != "A" || a.Number != 1 || a.Column != "backlog" || a.Priority != "medium" || a.CloseReason != "duplicate" || a.ClosedBy != "robot" || a.ClosedAt != closed.Data.ClosedAt || a.DoneAt != "") {
			t.Errorf("archived = %+v", a)
		}
	}
	reopened := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/reopen", boardsRobot, ""), http.StatusOK)
	if reopened.ActedAs != "robot" || reopened.Data.Closed || reopened.Data.Column != "backlog" {
		t.Errorf("reopened = %+v", reopened)
	}
	ready := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/reopen", boardsAlice, `{"to":"ready"}`), http.StatusOK)
	if ready.Data.Closed || ready.Data.Column != "ready" || ready.Data.ApprovedBy != "alice" {
		t.Errorf("reopened into ready = %+v", ready.Data)
	}
	if left := f.archive(""); len(left.Data) != 0 {
		t.Errorf("archive after reopening = %+v", left.Data)
	}
}

func TestCloseReopenAndArchiveRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	for _, title := range []string{"Open", "Closed"} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"`+title+`"}`), http.StatusCreated)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/close", boardsAlice, `{}`), http.StatusOK)
	cases := []struct {
		name, method, path, account, payload string
		status                               int
		code                                 string
	}{
		{"close a closed ticket", http.MethodPost, "/tickets/GJ-2/close", boardsAlice, `{}`, http.StatusConflict, "conflict"},
		{"long reason", http.MethodPost, "/tickets/GJ-1/close", boardsAlice, `{"reason":"` + strings.Repeat("x", 201) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"secret reason", http.MethodPost, "/tickets/GJ-1/close", boardsAlice, `{"reason":"ghp_` + strings.Repeat("aB3", 12) + `"}`, http.StatusUnprocessableEntity, "possible_secret"},
		{"bad json", http.MethodPost, "/tickets/GJ-1/close", boardsAlice, `{"reason":`, http.StatusBadRequest, "invalid_input"},
		{"close as a stranger", http.MethodPost, "/tickets/GJ-1/close", boardsBob, `{}`, http.StatusNotFound, "not_found"},
		{"reopen an open ticket", http.MethodPost, "/tickets/GJ-1/reopen", boardsAlice, `{}`, http.StatusConflict, "conflict"},
		{"agent into ready", http.MethodPost, "/tickets/GJ-2/reopen", boardsRobot, `{"to":"ready"}`, http.StatusForbidden, "forbidden"},
		{"into in progress", http.MethodPost, "/tickets/GJ-2/reopen", boardsAlice, `{"to":"in_progress"}`, http.StatusBadRequest, "invalid_input"},
		{"limit zero", http.MethodGet, "/boards/GJ/archive?limit=0", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"limit too high", http.MethodGet, "/boards/GJ/archive?limit=201", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"limit not a number", http.MethodGet, "/boards/GJ/archive?limit=all", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"bad cursor", http.MethodGet, "/boards/GJ/archive?cursor=x", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"long search", http.MethodGet, "/boards/GJ/archive?q=" + strings.Repeat("a", 201), boardsAlice, "", http.StatusRequestEntityTooLarge, "too_large"},
		{"archive as a stranger", http.MethodGet, "/boards/GJ/archive", boardsBob, "", http.StatusNotFound, "not_found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"code":"`+c.code+`"`) {
				t.Fatalf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
