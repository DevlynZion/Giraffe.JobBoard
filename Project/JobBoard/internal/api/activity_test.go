package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/activity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newActivityFixture(t *testing.T) *ticketsFixture {
	t.Helper()
	f := newTicketsFixture(t)
	tickets := ticket.New(f.store, write.New(f.store, time.Now), func() int64 { return 7000 })
	h, err := buildHandler(quietLogger(), Deps{Tickets: tickets, Activity: activity.New(f.store)}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func TestActivityOverTheAPI(t *testing.T) {
	f := newActivityFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T","description":"long text"}`), http.StatusCreated)
	decodeComment(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/comments", boardsRobot, `{"body":"some words"}`), http.StatusCreated)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsRobot, `{"title":"Other"}`), http.StatusCreated)
	read := func(query string) (entries []map[string]any, next string) {
		t.Helper()
		rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ/activity"+query, boardsRobot, "")
		var b struct {
			Data       []map[string]any `json:"data"`
			NextCursor string           `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("activity%s = %d %s", query, rec.Code, rec.Body.String())
		}
		for _, hidden := range []string{"long text", "some words", "token", "session"} {
			if strings.Contains(rec.Body.String(), hidden) {
				t.Errorf("activity%s shows %q: %s", query, hidden, rec.Body.String())
			}
		}
		return b.Data, b.NextCursor
	}
	if all, next := read(""); len(all) != 3 || all[0]["ticket"] != "GJ-2" || next != "" {
		t.Errorf("activity = %v, next %q", all, next)
	}
	first, next := read("?ticket=gj-1&limit=1")
	if len(first) != 1 || first[0]["action"] != "comment.add" || first[0]["field"] != "comment" || first[0]["interface"] != "api" || first[0]["redacted"] != false || next == "" {
		t.Fatalf("first page = %v, next %q", first, next)
	}
	if actor := first[0]["actor"].(map[string]any); actor["name"] != "robot" || actor["kind"] != "agent" {
		t.Errorf("actor = %v", actor)
	}
	rest, end := read("?ticket=gj-1&cursor=" + next)
	if len(rest) != 1 || end != "" {
		t.Fatalf("second page = %v, next %q", rest, end)
	}
	created := rest[0]["new_value"].(map[string]any)
	if hash, _ := created["description"].(map[string]any)["blob"].(string); len(hash) != 64 {
		t.Errorf("created = %v", created)
	}
	var fields []string
	for field := range rest[0] {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	if want := []string{"action", "actor", "at", "id", "interface", "message", "new_value", "redacted", "ticket"}; !slices.Equal(fields, want) {
		t.Errorf("fields = %v, want %v", fields, want)
	}
}

func TestActivityRefusals(t *testing.T) {
	f := newActivityFixture(t)
	for _, c := range []struct {
		path, account string
		status        int
	}{
		{"GJ/activity", boardsBob, http.StatusNotFound},
		{"NONE/activity", boardsAlice, http.StatusNotFound},
		{"GJ/activity?ticket=GJ-9", boardsAlice, http.StatusNotFound},
		{"GJ/activity?epic=GJ-E9", boardsAlice, http.StatusNotFound},
		{"GJ/activity?ticket=GJ-1&epic=GJ-E1", boardsAlice, http.StatusBadRequest},
		{"GJ/activity?ticket=GJ-1&ticket=GJ-2", boardsAlice, http.StatusBadRequest},
		{"GJ/activity?epic=GJ-E1&epic=GJ-E2", boardsAlice, http.StatusBadRequest},
		{"GJ/activity?ticket=OPS-1", boardsAlice, http.StatusBadRequest},
		{"GJ/activity?limit=201", boardsAlice, http.StatusBadRequest},
		{"GJ/activity?cursor=x", boardsAlice, http.StatusBadRequest},
	} {
		if rec := f.call(http.MethodGet, APIPrefix+"/boards/"+c.path, c.account, ""); rec.Code != c.status {
			t.Errorf("%s = %d %s, want %d", c.path, rec.Code, rec.Body.String(), c.status)
		}
	}
	if rec := newTicketsFixture(t).call(http.MethodGet, APIPrefix+"/boards/GJ/activity", boardsAlice, ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("without the service = %d, want 500", rec.Code)
	}
}
