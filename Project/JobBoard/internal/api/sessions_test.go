package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func decodeData[T any](t *testing.T, rec *httptest.ResponseRecorder) (data T, actedAs string) {
	t.Helper()
	var got struct {
		Data    T      `json:"data"`
		ActedAs string `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("answer = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	return got.Data, got.ActedAs
}

func TestAgentSessionOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work","column":"ready"}`), http.StatusCreated)
	claimed, _ := decodeData[claimedView](t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/claim", boardsRobot, ""))
	path := APIPrefix + "/sessions/" + claimed.SessionID

	beat, actedAs := decodeData[map[string]int64](t, f.call(http.MethodPost, path+"/heartbeat", boardsRobot, ""))
	if len(beat) != 2 || beat["interval_ms"] != 300000 || beat["stale_timeout_ms"] != 1800000 || actedAs != "robot" {
		t.Errorf("heartbeat = %v by %q", beat, actedAs)
	}
	state, _ := decodeData[agentSessionView](t, f.call(http.MethodGet, path, boardsRobot, ""))
	if state.SessionID != claimed.SessionID || state.Ticket != "GJ-1" || state.Kind != "claim" || state.State != "active" || state.LastSeenAt == "" || state.EndedAt != "" || state.EndReason != "" {
		t.Errorf("state = %+v", state)
	}

	for _, c := range []struct {
		name, method, path, account, payload, code string
		status                                     int
	}{
		{"heartbeat of another account", http.MethodPost, path + "/heartbeat", boardsAlice, "", "forbidden", http.StatusForbidden},
		{"state of another account", http.MethodGet, path, boardsAlice, "", "forbidden", http.StatusForbidden},
		{"end by another account", http.MethodPost, path + "/end", boardsAlice, `{"reason":"session_ended"}`, "forbidden", http.StatusForbidden},
		{"unknown session", http.MethodPost, APIPrefix + "/sessions/none/heartbeat", boardsRobot, "", "not_found", http.StatusNotFound},
		{"end without a reason", http.MethodPost, path + "/end", boardsRobot, "", "invalid_input", http.StatusBadRequest},
		{"end with another reason", http.MethodPost, path + "/end", boardsRobot, `{"reason":"released"}`, "invalid_input", http.StatusBadRequest},
	} {
		rec := f.call(c.method, c.path, c.account, c.payload)
		if e := decodeErr(t, rec).Error; rec.Code != c.status || e.Code != c.code {
			t.Errorf("%s = %d %+v, want %d %s", c.name, rec.Code, e, c.status, c.code)
		}
	}

	ended, actedAs := decodeData[agentSessionView](t, f.call(http.MethodPost, path+"/end", boardsRobot, `{"reason":"session_ended"}`))
	if ended.State != "ended" || ended.EndReason != "session_ended" || ended.EndedAt == "" || actedAs != "robot" {
		t.Errorf("ended = %+v by %q", ended, actedAs)
	}
	refused := f.call(http.MethodPost, path+"/heartbeat", boardsRobot, "")
	if e := decodeErr(t, refused).Error; refused.Code != http.StatusNotFound || e.Code != "not_found" || e.Details["end_reason"] != "session_ended" {
		t.Errorf("heartbeat after the end = %d %+v", refused.Code, e)
	}
	still := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsRobot, ""), http.StatusOK)
	if still.Data.Column != "in_progress" || still.Data.Claim == nil {
		t.Errorf("ticket = %+v, want the claim to stay", still.Data)
	}
}
