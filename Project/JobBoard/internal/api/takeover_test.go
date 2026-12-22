package api

import (
	"net/http"
	"testing"
)

func TestTakeoverOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work","column":"ready"}`), http.StatusCreated)
	claimed, _ := decodeData[claimedView](t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/claim", boardsRobot, ""))
	heartbeat := APIPrefix + "/sessions/" + claimed.SessionID + "/heartbeat"
	const path = APIPrefix + "/tickets/GJ-1/takeover"
	for _, payload := range []string{"", `{}`, `{"confirm":false}`} {
		rec := f.call(http.MethodPost, path, boardsAlice, payload)
		e := decodeErr(t, rec).Error
		if rec.Code != http.StatusConflict || e.Code != "conflict" || e.Details["holder"] != "robot" || e.Details["warning"] != "robot is actively working on this, last heartbeat 0 min ago. Take over anyway?" {
			t.Errorf("unconfirmed %q = %d %+v", payload, rec.Code, e)
		}
	}
	for _, c := range []struct {
		name, account, payload, code string
		status                       int
	}{
		{"agent", boardsRobot, `{"confirm":true}`, "forbidden", http.StatusForbidden},
		{"not a member", boardsBob, `{"confirm":true}`, "not_found", http.StatusNotFound},
		{"bad json", boardsAlice, `{"confirm":"yes"}`, "invalid_input", http.StatusBadRequest},
	} {
		rec := f.call(http.MethodPost, path, c.account, c.payload)
		if e := decodeErr(t, rec).Error; rec.Code != c.status || e.Code != c.code {
			t.Errorf("%s = %d %+v, want %d %s", c.name, rec.Code, e, c.status, c.code)
		}
	}
	if rec := f.call(http.MethodPost, heartbeat, boardsRobot, ""); rec.Code != http.StatusOK {
		t.Errorf("heartbeat before the takeover = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeTicket(t, f.call(http.MethodPost, path, boardsAlice, `{"confirm":true}`), http.StatusOK)
	if got.Data.Column != "in_progress" || got.Data.Claim == nil || got.Data.Claim.Holder != "alice" {
		t.Errorf("taken over = %+v", got.Data)
	}
	rec := f.call(http.MethodPost, heartbeat, boardsRobot, "")
	if e := decodeErr(t, rec).Error; rec.Code != http.StatusConflict || e.Code != "taken_over" || e.Details["end_reason"] != "taken_over" {
		t.Errorf("heartbeat after the takeover = %d %+v", rec.Code, e)
	}
}
