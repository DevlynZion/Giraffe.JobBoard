package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/redact"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newRedactionsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	for _, q := range []string{
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 3, 1)`,
	} {
		if _, err := f.store.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	pipeline := write.New(f.store, time.Now)
	deps := Deps{
		StepUps:    f.stepUps,
		Tickets:    ticket.New(f.store, pipeline, func() int64 { return 7000 }),
		Redactions: redact.New(f.store, pipeline, f.stepUps),
	}
	h, err := buildHandler(quietLogger(), deps, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func TestRedactOverTheAPI(t *testing.T) {
	f := newRedactionsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T","description":"secret plan"}`, ""), http.StatusCreated)
	decodeComment(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/comments", boardsRobot, `{"body":"secret word"}`, ""), http.StatusCreated)

	rec := f.admin(http.MethodPost, APIPrefix+"/redactions", `{"type":"comment","id":1,"reason":"leaked token"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var b struct {
		Data    redactionView `json:"data"`
		ActedAs string        `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	const tombstone = "redacted by alice, reason: leaked token"
	if d := b.Data; b.ActedAs != "alice" || d.Type != "comment" || d.ID != 1 || d.Ticket != "GJ-1" || d.Tombstone != tombstone || d.Reason != "leaked token" || d.RedactedBy != "alice" || d.RedactedAt == "" || len(d.Activity) != 1 {
		t.Errorf("redaction = %+v", b)
	}
	if rec := f.admin(http.MethodPost, APIPrefix+"/redactions", `{"type":"description","ticket":"GJ-1","reason":"leaked token"}`); rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	shown := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsRobot, "", ""), http.StatusOK).Data
	c := shown.CommentPage.Items[0]
	if shown.Description != tombstone || c.Body != tombstone || !c.Redacted || c.RedactedBy != "alice" || c.RedactedAt == "" || c.RedactionReason != "leaked token" || c.Removed {
		t.Errorf("shown = %q, %+v", shown.Description, c)
	}
}

func TestRedactRefusals(t *testing.T) {
	f := newRedactionsFixture(t)
	for _, c := range []struct {
		name, account, payload string
		status                 int
		code                   string
	}{
		{"agent", boardsRobot, `{"type":"comment","id":1,"reason":"x"}`, http.StatusForbidden, "forbidden"},
		{"missing comment", boardsAlice, `{"type":"comment","id":1,"reason":"x"}`, http.StatusNotFound, "not_found"},
		{"unknown type", boardsAlice, `{"type":"title","id":1,"reason":"x"}`, http.StatusBadRequest, "invalid_input"},
		{"no reason", boardsAlice, `{"type":"comment","id":1}`, http.StatusBadRequest, "invalid_input"},
		{"bad JSON", boardsAlice, `{`, http.StatusBadRequest, "invalid_input"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(http.MethodPost, APIPrefix+"/redactions", c.account, c.payload, "")
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}

func TestRedactWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodPost, APIPrefix+"/redactions", body(`{}`), withKey())
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
