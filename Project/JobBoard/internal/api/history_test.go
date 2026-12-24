package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestTicketHistoryOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	decodeTicket(t, f.call(http.MethodPatch, APIPrefix+"/tickets/GJ-1", boardsAlice, `{"priority":"low"}`), http.StatusOK)
	read := func(query string) (entries []historyEntryView, next string) {
		t.Helper()
		rec := f.call(http.MethodGet, APIPrefix+"/tickets/gj-1/history"+query, boardsRobot, "")
		var b struct {
			Data       []historyEntryView `json:"data"`
			NextCursor string             `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("history%s = %d %s", query, rec.Code, rec.Body.String())
		}
		return b.Data, b.NextCursor
	}
	first, next := read("?limit=1")
	if len(first) != 1 || first[0].Action != "ticket.edit" || first[0].Field != "priority" || string(first[0].OldValue) != `"medium"` || string(first[0].NewValue) != `"low"` ||
		first[0].Actor == nil || *first[0].Actor != (personView{Name: "alice", Kind: "human"}) || first[0].Interface != "api" || first[0].At == "" || next == "" {
		t.Errorf("first page = %+v, next %q", first, next)
	}
	if rest, end := read("?cursor=" + next); len(rest) != 1 || rest[0].Action != "ticket.create" || end != "" {
		t.Errorf("second page = %+v, next %q", rest, end)
	}
	for _, c := range []struct {
		path, account string
		status        int
	}{
		{"GJ-1/history", boardsBob, http.StatusNotFound},
		{"GJ-9/history", boardsAlice, http.StatusNotFound},
		{"GJ-1/history?limit=0", boardsAlice, http.StatusBadRequest},
		{"GJ-1/history?cursor=x", boardsAlice, http.StatusBadRequest},
	} {
		if rec := f.call(http.MethodGet, APIPrefix+"/tickets/"+c.path, c.account, ""); rec.Code != c.status {
			t.Errorf("%s = %d %s, want %d", c.path, rec.Code, rec.Body.String(), c.status)
		}
	}
}

func TestTheListNamesPullRequests(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	if rec := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsAlice, `{"kind":"pr","value":"https://github.com/o/r/pull/8"}`); rec.Code != http.StatusOK {
		t.Fatalf("link = %d %s", rec.Code, rec.Body.String())
	}
	rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ/tickets", boardsAlice, "")
	if want := `"pull_requests":[{"owner":"o","repo":"r","number":8}]`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("list = %s, want %s", rec.Body.String(), want)
	}
}
