package api

import (
	"net/http"
	"testing"
)

func TestReviewFlowOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work","column":"ready"}`), http.StatusCreated)
	if rec := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/claim", boardsRobot, ""); rec.Code != http.StatusOK {
		t.Fatalf("claim = %d %s", rec.Code, rec.Body.String())
	}
	held := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/review", boardsRobot, ""), http.StatusOK)
	if held.ActedAs != "robot" || held.Data.Column != "review" || held.Data.Author != "robot" || held.Data.Claim == nil || held.Data.Claim.Kind != "review_hold" {
		t.Errorf("handed over = %+v", held)
	}
	back := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/request-changes", boardsAlice, `{"comment":"Add a test"}`), http.StatusOK)
	if back.Data.Column != "in_progress" || back.Data.Claim == nil || back.Data.Claim.Kind != "claim" || back.Data.Claim.Holder != "robot" || back.Data.Comments != 1 {
		t.Errorf("sent back = %+v", back.Data)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/review", boardsRobot, ""), http.StatusOK)
	done := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/approve", boardsAlice, ""), http.StatusOK)
	if done.Data.Column != "done" || done.Data.DoneAt == "" || done.Data.Claim != nil {
		t.Errorf("approved = %+v", done.Data)
	}
}

func TestReviewRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work","column":"ready"}`), http.StatusCreated)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Other"}`), http.StatusCreated)
	if rec := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/claim", boardsAlice, ""); rec.Code != http.StatusOK {
		t.Fatalf("claim = %d %s", rec.Code, rec.Body.String())
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/review", boardsAlice, ""), http.StatusOK)
	for _, c := range []struct {
		name, path, account, payload, code string
		status                             int
	}{
		{"own approval", "/tickets/GJ-1/approve", boardsAlice, "", "forbidden", http.StatusForbidden},
		{"no comment", "/tickets/GJ-1/request-changes", boardsAlice, "", "invalid_input", http.StatusBadRequest},
		{"own changes", "/tickets/GJ-1/request-changes", boardsAlice, `{"comment":"Fix"}`, "forbidden", http.StatusForbidden},
		{"nothing to hand over", "/tickets/GJ-2/review", boardsAlice, "", "conflict", http.StatusConflict},
		{"not in review", "/tickets/GJ-2/approve", boardsAlice, "", "conflict", http.StatusConflict},
		{"no such ticket", "/tickets/GJ-9/approve", boardsAlice, "", "not_found", http.StatusNotFound},
		{"not a member", "/tickets/GJ-1/approve", boardsBob, "", "not_found", http.StatusNotFound},
	} {
		rec := f.call(http.MethodPost, APIPrefix+c.path, c.account, c.payload)
		if e := decodeErr(t, rec).Error; rec.Code != c.status || e.Code != c.code {
			t.Errorf("%s = %d %+v, want %d %s", c.name, rec.Code, e, c.status, c.code)
		}
	}
}
