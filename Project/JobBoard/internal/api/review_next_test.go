package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func (f *ticketsFixture) handOver(title string) {
	f.t.Helper()
	made := decodeTicket(f.t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"`+title+`","column":"ready"}`), http.StatusCreated)
	if rec := f.call(http.MethodPost, APIPrefix+"/tickets/"+made.Data.ID+"/claim", boardsAlice, ""); rec.Code != http.StatusOK {
		f.t.Fatalf("claim = %d %s", rec.Code, rec.Body.String())
	}
	decodeTicket(f.t, f.call(http.MethodPost, APIPrefix+"/tickets/"+made.Data.ID+"/review", boardsAlice, ""), http.StatusOK)
}

func (f *ticketsFixture) reviewModel(name string) {
	f.t.Helper()
	if _, err := f.store.Task.Writer.Exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (1, 'review_model', ?, 1)`, `"`+name+`"`); err != nil {
		f.t.Fatal(err)
	}
}

func TestReviewNextOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	f.reviewModel("mixed")
	f.handOver("Work")
	rec := f.call(http.MethodPost, APIPrefix+"/boards/gj/review-next", boardsRobot, `{"wait_ms":60000,"process_id":7,"process_started_at":"2026-12-22T08:00:00Z"}`)
	var got struct {
		Data    claimedView `json:"data"`
		ActedAs string      `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("review-next = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	tk := got.Data.Ticket
	if got.ActedAs != "robot" || got.Data.SessionID == "" || got.Data.HeartbeatIntervalMS <= 0 || tk.Column != "review" || tk.ReviewClaim == nil || tk.ReviewClaim.Holder != "robot" || tk.ReviewClaim.Kind != "review" {
		t.Errorf("claimed = %+v", got)
	}
	approved := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/approve", boardsRobot, ""), http.StatusOK)
	if approved.Data.Column != "review" || approved.Data.AgentApprovedBy != "robot" || approved.Data.AgentApprovedAt == "" || approved.Data.ReviewClaim != nil {
		t.Errorf("approved = %+v", approved.Data)
	}
	f.handOver("More")
	if rec := f.call(http.MethodPost, APIPrefix+"/boards/GJ/review-next", boardsRobot, ""); rec.Code != http.StatusOK {
		t.Errorf("review-next without a body = %d %s", rec.Code, rec.Body.String())
	}
	back := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/request-changes", boardsRobot, `{"comment":"Add a test"}`), http.StatusOK)
	if back.Data.Column != "in_progress" || back.Data.ReviewClaim != nil {
		t.Errorf("sent back = %+v", back.Data)
	}
}

func TestReviewNextRefusalsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	refused := func(account, payload, code string, status int) {
		t.Helper()
		rec := f.call(http.MethodPost, APIPrefix+"/boards/GJ/review-next", account, payload)
		if e := decodeErr(t, rec).Error; rec.Code != status || e.Code != code {
			t.Errorf("%s %s = %d %+v, want %d %s", account, payload, rec.Code, e, status, code)
		}
	}
	refused(boardsRobot, "", "review_not_enabled", http.StatusConflict)
	f.reviewModel("agent")
	refused(boardsRobot, "", "no_work", http.StatusNotFound)
	refused(boardsAlice, "", "forbidden", http.StatusForbidden)
	refused(boardsBob, "", "not_found", http.StatusNotFound)
	refused(boardsRobot, `{"wait_ms":-1}`, "invalid_input", http.StatusBadRequest)
	refused(boardsRobot, `{"process_id":7}`, "invalid_input", http.StatusBadRequest)
	refused(boardsRobot, `{`, "invalid_input", http.StatusBadRequest)
}

func TestReviewNextIsALongPoll(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, rt := range h.Routes() {
		if rt.Pattern == APIPrefix+"/boards/{key}/review-next" {
			if rt.Method != http.MethodPost || rt.WriteTimeout != LongPollWriteTimeout || !rt.NeedsAuth() {
				t.Errorf("route = %+v", rt)
			}
			return
		}
	}
	t.Error("review-next is not registered")
}
