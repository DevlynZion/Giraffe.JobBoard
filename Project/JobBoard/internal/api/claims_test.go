package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestClaimAndReleaseOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work","column":"ready"}`), http.StatusCreated)
	rec := f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/claim", boardsRobot, `{"branch":"feat/work","process_id":7,"process_started_at":"2026-12-22T08:00:00Z"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data    claimedView `json:"data"`
		ActedAs string      `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	c := got.Data
	if got.ActedAs != "robot" || c.SessionID == "" || c.HeartbeatIntervalMS != 300000 || c.Warnings == nil || len(c.Warnings) != 0 {
		t.Errorf("claimed = %+v", got)
	}
	if c.Ticket.Column != "in_progress" || c.Ticket.Branch != "feat/work" || c.Ticket.Claim == nil || c.Ticket.Claim.Holder != "robot" {
		t.Errorf("ticket = %+v", c.Ticket)
	}

	refused := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/claim", boardsAlice, "")
	e := decodeErr(t, refused).Error
	if refused.Code != http.StatusConflict || e.Code != "already_claimed" || e.Details["holder"] != "robot" || e.Details["since"] != c.Ticket.Claim.ClaimedAt {
		t.Errorf("second claim = %d %+v", refused.Code, e)
	}
	released := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/release", boardsRobot, ""), http.StatusOK)
	if released.Data.Column != "ready" || released.Data.Claim != nil {
		t.Errorf("released = %+v", released.Data)
	}
	human := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/claim", boardsAlice, "")
	var raw struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(human.Body.Bytes(), &raw); err != nil || human.Code != http.StatusOK {
		t.Fatalf("human claim = %d %s (%v)", human.Code, human.Body.String(), err)
	}
	if _, ok := raw.Data["session_id"]; ok {
		t.Error("a human claim has a session")
	}
	backlog := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/release", boardsAlice, `{"to":"backlog"}`), http.StatusOK)
	if backlog.Data.Column != "backlog" {
		t.Errorf("column = %q, want backlog", backlog.Data.Column)
	}
}

func TestClaimRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work"}`), http.StatusCreated)
	for _, c := range []struct {
		name, path, account, payload, code string
		status                             int
	}{
		{"agent on backlog", "/tickets/GJ-1/claim", boardsRobot, "", "conflict", http.StatusConflict},
		{"bad start time", "/tickets/GJ-1/claim", boardsAlice, `{"process_id":7,"process_started_at":"noon"}`, "invalid_input", http.StatusBadRequest},
		{"bad json", "/tickets/GJ-1/claim", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
		{"no such ticket", "/tickets/GJ-9/claim", boardsAlice, "", "not_found", http.StatusNotFound},
		{"not a member", "/tickets/GJ-1/claim", boardsBob, "", "not_found", http.StatusNotFound},
		{"release unclaimed", "/tickets/GJ-1/release", boardsAlice, "", "conflict", http.StatusConflict},
		{"release to review", "/tickets/GJ-1/release", boardsAlice, `{"to":"review"}`, "invalid_input", http.StatusBadRequest},
	} {
		rec := f.call(http.MethodPost, APIPrefix+c.path, c.account, c.payload)
		if e := decodeErr(t, rec).Error; rec.Code != c.status || e.Code != c.code {
			t.Errorf("%s = %d %+v, want %d %s", c.name, rec.Code, e, c.status, c.code)
		}
	}
}
