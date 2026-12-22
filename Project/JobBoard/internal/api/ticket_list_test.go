package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type ticketListBody struct {
	Data       []listedTicketView `json:"data"`
	NextCursor string             `json:"next_cursor"`
}

func (f *ticketsFixture) list(path string) ticketListBody {
	f.t.Helper()
	rec := f.call(http.MethodGet, APIPrefix+"/boards/gj/"+path, boardsRobot, "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
	}
	var b ticketListBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (b ticketListBody) ids() string {
	ids := make([]string, len(b.Data))
	for i, t := range b.Data {
		ids[i] = t.ID
	}
	return strings.Join(ids, " ")
}

func TestListTicketsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	if rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ/tickets", boardsAlice, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"data":[]}` {
		t.Errorf("empty list = %d %s", rec.Code, rec.Body.String())
	}
	for _, payload := range []string{`{"title":"Alpha","priority":"high"}`, `{"title":"Beta","column":"ready"}`, `{"title":"Gamma"}`, `{"title":"Delta"}`} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, payload), http.StatusCreated)
	}
	if rec := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-3/comments", boardsAlice, `{"body":"mentions a zebra"}`); rec.Code != http.StatusCreated {
		t.Fatalf("comment = %d %s", rec.Code, rec.Body.String())
	}
	decodeTicket(t, f.call(http.MethodPatch, APIPrefix+"/tickets/GJ-3", boardsAlice, `{"assignee":"robot"}`), http.StatusOK)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-4/move", boardsAlice, `{"to":"done"}`), http.StatusOK)
	for query, want := range map[string]string{
		"tickets":                          "GJ-1 GJ-3 GJ-2",
		"tickets?column=ready&column=done": "GJ-2 GJ-4",
		"tickets?q=" + url.QueryEscape("Zebra gamma"):            "GJ-3",
		"tickets?priority=high":                                  "GJ-1",
		"tickets?assignee=robot":                                 "GJ-3",
		"tickets?blocked=true":                                   "",
		"tickets?flagged=false&blocked=false&label=&column=done": "GJ-4",
	} {
		if got := f.list(query).ids(); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	if got := f.list("tickets?column=").ids(); got != "GJ-1 GJ-3 GJ-2" {
		t.Errorf("empty column = %q", got)
	}
	first := f.list("tickets?limit=2")
	if first.ids() != "GJ-1 GJ-3" || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	if second := f.list("tickets?limit=2&cursor=" + first.NextCursor); second.ids() != "GJ-2" || second.NextCursor != "" {
		t.Errorf("second page = %+v", second)
	}
	if row := first.Data[1]; row.Title != "Gamma" || row.Column != "backlog" || row.Priority != "medium" || row.Assignee == nil || *row.Assignee != (personView{Name: "robot", Kind: "agent"}) || row.Labels == nil || row.Holder != nil {
		t.Errorf("row = %+v", row)
	}
	for _, id := range []string{"GJ-1", "GJ-3"} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/"+id+"/close", boardsAlice, ""), http.StatusOK)
	}
	if got := f.archive("?q=zebra"); len(got.Data) != 1 || got.Data[0].ID != "GJ-3" {
		t.Errorf("archive search = %+v", got)
	}
	if got := f.list("tickets?column=closed&q=alpha"); got.ids() != "GJ-1" || !got.Data[0].Closed {
		t.Errorf("closed search = %+v", got)
	}
}

func TestListTicketsRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	for _, c := range []struct {
		query, account string
		status         int
		detail         string
	}{
		{"?limit=201", boardsAlice, http.StatusBadRequest, `"field":"limit"`},
		{"?cursor=x", boardsAlice, http.StatusBadRequest, `"field":"cursor"`},
		{"?column=nope", boardsAlice, http.StatusBadRequest, `"field":"column"`},
		{"?blocked=1", boardsAlice, http.StatusBadRequest, `"field":"blocked"`},
		{"?flagged=yes", boardsAlice, http.StatusBadRequest, `"field":"flagged"`},
		{"?label=a&label=b", boardsAlice, http.StatusBadRequest, `"field":"label"`},
		{"?q=" + strings.Repeat("a", 201), boardsAlice, http.StatusRequestEntityTooLarge, `"field":"q"`},
		{"", boardsBob, http.StatusNotFound, `"code":"not_found"`},
	} {
		rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ/tickets"+c.query, c.account, "")
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.detail) {
			t.Errorf("%s = %d %s, want %d %s", c.query, rec.Code, rec.Body.String(), c.status, c.detail)
		}
	}
}
