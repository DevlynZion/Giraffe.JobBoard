package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type epicBody struct {
	Data    epicView `json:"data"`
	ActedAs string   `json:"acted_as"`
}

func decodeEpic(t *testing.T, rec *httptest.ResponseRecorder, status int) epicBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b epicBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEpicsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	rec := f.call(http.MethodPost, APIPrefix+"/boards/GJ/epics", boardsRobot, `{"title":"Login revamp","description":"Goal"}`)
	created := decodeEpic(t, rec, http.StatusCreated)
	if e := created.Data; created.ActedAs != "robot" || e.ID != "GJ-E1" || e.Title != "Login revamp" || e.Description != "Goal" || e.Colour != "blue" || e.State != "open" || e.Progress.Percent != nil {
		t.Errorf("created = %+v", created)
	}
	if !strings.Contains(rec.Body.String(), `"progress":{"columns":{"backlog":0,"ready":0,"in_progress":0,"review":0,"done":0},"closed":0,"finished":0,"total":0,"blocked":0,"flagged":0}`) {
		t.Errorf("empty progress = %s", rec.Body.String())
	}
	in := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"In","epic":"GJ-E1"}`), http.StatusCreated)
	if in.Data.Epic == nil || in.Data.Epic.ID != "GJ-E1" {
		t.Errorf("ticket created in the epic = %+v", in.Data)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Later"}`), http.StatusCreated)
	added := decodeTicket(t, f.call(http.MethodPut, APIPrefix+"/tickets/GJ-2/epic", boardsRobot, `{"epic":"GJ-E1"}`), http.StatusOK)
	if added.Data.Epic == nil || added.Data.Epic.Title != "Login revamp" {
		t.Errorf("added = %+v", added.Data)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/move", boardsAlice, `{"to":"done"}`), http.StatusOK)
	shown := decodeEpic(t, f.call(http.MethodGet, APIPrefix+"/epics/gj-e1", boardsRobot, ""), http.StatusOK).Data
	if p := shown.Progress; p.Columns.Done != 1 || p.Columns.Backlog != 1 || p.Total != 2 || p.Percent == nil || *p.Percent != 50 {
		t.Errorf("progress = %+v", p)
	}
	edited := decodeEpic(t, f.call(http.MethodPatch, APIPrefix+"/epics/GJ-E1", boardsRobot, `{"revision":1,"title":"Login","colour":"pink"}`), http.StatusOK).Data
	if edited.Title != "Login" || edited.Colour != "pink" || edited.Revision != 2 {
		t.Errorf("edited = %+v", edited)
	}
	removed := decodeTicket(t, f.call(http.MethodPut, APIPrefix+"/tickets/GJ-1/epic", boardsAlice, `{"epic":null}`), http.StatusOK)
	if removed.Data.Epic != nil {
		t.Errorf("removed = %+v", removed.Data)
	}

	warned := f.call(http.MethodPost, APIPrefix+"/epics/GJ-E1/close", boardsAlice, "")
	if e := decodeErr(t, warned).Error; warned.Code != http.StatusConflict || e.Details["field"] != "confirm_open_tickets" || e.Details["reason"] != "1 of 1 tickets are not done. Close anyway?" {
		t.Errorf("warning = %d %+v", warned.Code, e)
	}
	closed := decodeEpic(t, f.call(http.MethodPost, APIPrefix+"/epics/GJ-E1/close", boardsAlice, `{"confirm_open_tickets":true}`), http.StatusOK).Data
	if closed.State != "closed" || closed.Progress.Closed != 1 || closed.ClosedBy != "alice" || closed.ClosedAt == "" {
		t.Errorf("closed = %+v", closed)
	}
	if e := decodeEpic(t, f.call(http.MethodPost, APIPrefix+"/epics/GJ-E1/reopen", boardsRobot, ""), http.StatusOK).Data; e.State != "open" {
		t.Errorf("reopened = %+v", e)
	}

	decodeEpic(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/epics", boardsAlice, `{"title":"Empty"}`), http.StatusCreated)
	list := f.call(http.MethodGet, APIPrefix+"/boards/GJ/epics?limit=1", boardsRobot, "")
	var page struct {
		Data       []map[string]any `json:"data"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil || list.Code != http.StatusOK {
		t.Fatalf("list = %d %s (%v)", list.Code, list.Body.String(), err)
	}
	if len(page.Data) != 1 || page.Data[0]["id"] != "GJ-E2" || page.Data[0]["progress"] == nil || page.NextCursor == "" {
		t.Errorf("page = %+v", page)
	}
	if _, ok := page.Data[0]["description"]; ok {
		t.Error("a list row holds the description")
	}
	if e := decodeEpic(t, f.call(http.MethodDelete, APIPrefix+"/epics/GJ-E2", boardsAlice, ""), http.StatusOK).Data; e.ID != "GJ-E2" {
		t.Errorf("deleted = %+v", e)
	}
}

func TestEpicRefusalsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeEpic(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/epics", boardsAlice, `{"title":"One"}`), http.StatusCreated)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T","epic":"GJ-E1"}`), http.StatusCreated)
	for _, c := range []struct {
		name, method, path, account, payload, code string
		status                                     int
	}{
		{"no title", http.MethodPost, "/boards/GJ/epics", boardsAlice, `{}`, "invalid_input", http.StatusBadRequest},
		{"bad json", http.MethodPost, "/boards/GJ/epics", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
		{"create by a non-member", http.MethodPost, "/boards/GJ/epics", boardsBob, `{"title":"T"}`, "not_found", http.StatusNotFound},
		{"list by a non-member", http.MethodGet, "/boards/GJ/epics", boardsBob, "", "not_found", http.StatusNotFound},
		{"list with a bad limit", http.MethodGet, "/boards/GJ/epics?limit=0", boardsAlice, "", "invalid_input", http.StatusBadRequest},
		{"show by a non-member", http.MethodGet, "/epics/GJ-E1", boardsBob, "", "not_found", http.StatusNotFound},
		{"show a ticket ID", http.MethodGet, "/epics/GJ-1", boardsAlice, "", "invalid_input", http.StatusBadRequest},
		{"edit without a revision", http.MethodPatch, "/epics/GJ-E1", boardsAlice, `{"title":"X"}`, "conflict", http.StatusConflict},
		{"edit with bad json", http.MethodPatch, "/epics/GJ-E1", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
		{"agent closes early", http.MethodPost, "/epics/GJ-E1/close", boardsRobot, `{"confirm_open_tickets":true}`, "forbidden", http.StatusForbidden},
		{"close with bad json", http.MethodPost, "/epics/GJ-E1/close", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
		{"reopen an open epic", http.MethodPost, "/epics/GJ-E1/reopen", boardsAlice, "", "conflict", http.StatusConflict},
		{"delete with tickets", http.MethodDelete, "/epics/GJ-E1", boardsAlice, "", "conflict", http.StatusConflict},
		{"membership without epic", http.MethodPut, "/tickets/GJ-1/epic", boardsAlice, `{}`, "invalid_input", http.StatusBadRequest},
		{"membership with a number", http.MethodPut, "/tickets/GJ-1/epic", boardsAlice, `{"epic":1}`, "invalid_input", http.StatusBadRequest},
		{"unknown epic", http.MethodPut, "/tickets/GJ-1/epic", boardsAlice, `{"epic":"GJ-E9"}`, "invalid_input", http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
