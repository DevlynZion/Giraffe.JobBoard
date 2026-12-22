package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (f *ticketsFixture) preview(query, account string) []listedTicketView {
	f.t.Helper()
	rec := f.call(http.MethodGet, APIPrefix+"/boards/gj/next"+query, account, "")
	var got struct {
		Data []listedTicketView `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.Data == nil {
		f.t.Fatalf("next%s = %d %s (%v)", query, rec.Code, rec.Body.String(), err)
	}
	return got.Data
}

func TestClaimNextAndNextOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	if got := f.preview("", boardsRobot); len(got) != 0 {
		t.Errorf("preview of an empty board = %+v", got)
	}
	for _, payload := range []string{`{"title":"Later","column":"ready"}`, `{"title":"Sooner","column":"ready","priority":"urgent"}`} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, payload), http.StatusCreated)
	}
	if got := f.preview("?only_mine=true", boardsRobot); len(got) != 2 || got[0].ID != "GJ-2" || got[1].ID != "GJ-1" || got[0].Column != "ready" {
		t.Errorf("preview = %+v", got)
	}
	if got := f.preview("?limit=1", boardsRobot); len(got) != 1 {
		t.Errorf("preview with limit 1 = %+v", got)
	}

	rec := f.call(http.MethodPost, APIPrefix+"/boards/gj/claim-next", boardsRobot, `{"only_mine":true,"wait_ms":60000,"branch":"feat/next","process_id":7,"process_started_at":"2026-12-22T08:00:00Z"}`)
	var got struct {
		Data    claimedView `json:"data"`
		ActedAs string      `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("claim-next = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	c := got.Data
	if got.ActedAs != "robot" || c.SessionID == "" || c.HeartbeatIntervalMS != 300000 || len(c.Warnings) != 0 {
		t.Errorf("claimed = %+v", got)
	}
	if c.Ticket.ID != "GJ-2" || c.Ticket.Column != "in_progress" || c.Ticket.Branch != "feat/next" || c.Ticket.Claim == nil || c.Ticket.Claim.Holder != "robot" {
		t.Errorf("ticket = %+v", c.Ticket)
	}
	limited := f.call(http.MethodPost, APIPrefix+"/boards/GJ/claim-next", boardsRobot, "")
	if e := decodeErr(t, limited).Error; limited.Code != http.StatusConflict || e.Code != "claim_limit" {
		t.Errorf("above the limit = %d %+v", limited.Code, e)
	}
	if rec := f.call(http.MethodPost, APIPrefix+"/boards/GJ/claim-next", boardsAlice, ""); rec.Code != http.StatusOK {
		t.Errorf("claim-next without a body = %d %s", rec.Code, rec.Body.String())
	}
	none := f.call(http.MethodPost, APIPrefix+"/boards/GJ/claim-next", boardsAlice, "")
	if e := decodeErr(t, none).Error; none.Code != http.StatusNotFound || e.Code != "no_work" {
		t.Errorf("without work = %d %+v", none.Code, e)
	}
}

func TestClaimNextAndNextRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	for _, c := range []struct {
		method, path, account, payload, code string
		status                               int
	}{
		{http.MethodPost, "/boards/GJ/claim-next", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
		{http.MethodPost, "/boards/GJ/claim-next", boardsAlice, `{"wait_ms":-1}`, "invalid_input", http.StatusBadRequest},
		{http.MethodPost, "/boards/GJ/claim-next", boardsAlice, `{"process_id":7,"process_started_at":"noon"}`, "invalid_input", http.StatusBadRequest},
		{http.MethodPost, "/boards/GJ/claim-next", boardsAlice, `{"epic":"GJ-E9"}`, "invalid_input", http.StatusBadRequest},
		{http.MethodPost, "/boards/GJ/claim-next", boardsBob, "", "not_found", http.StatusNotFound},
		{http.MethodGet, "/boards/GJ/next", boardsBob, "", "not_found", http.StatusNotFound},
		{http.MethodGet, "/boards/GJ/next?limit=0", boardsAlice, "", "invalid_input", http.StatusBadRequest},
		{http.MethodGet, "/boards/GJ/next?only_mine=maybe", boardsAlice, "", "invalid_input", http.StatusBadRequest},
		{http.MethodGet, "/boards/GJ/next?epic=GJ-E1&epic=GJ-E2", boardsAlice, "", "invalid_input", http.StatusBadRequest},
	} {
		rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
		if e := decodeErr(t, rec).Error; rec.Code != c.status || e.Code != c.code {
			t.Errorf("%s %s %s = %d %+v, want %d %s", c.method, c.path, c.payload, rec.Code, e, c.status, c.code)
		}
	}
}

func (f *ticketsFixture) wantParked(n int) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.waiters.Parked(1) != n {
		if time.Now().After(deadline) {
			f.t.Fatalf("%d requests are waiting, want %d", f.waiters.Parked(1), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestClaimNextWaitsForWorkOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	type answer struct {
		status int
		body   string
		err    error
	}
	claimNext := func(ctx context.Context, key, payload string) <-chan answer {
		out := make(chan answer, 1)
		go func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+APIPrefix+"/boards/GJ/claim-next", strings.NewReader(payload))
			if err != nil {
				out <- answer{err: err}
				return
			}
			req.Header.Set(testAccountHeader, boardsRobot)
			req.Header.Set(HeaderIdempotencyKey, key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := srv.Client().Do(req)
			if err != nil {
				out <- answer{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			text, err := io.ReadAll(resp.Body)
			out <- answer{status: resp.StatusCode, body: string(text), err: err}
		}()
		return out
	}

	if a := <-claimNext(context.Background(), "short", `{"wait_ms":20}`); a.err != nil || a.status != http.StatusNotFound || !strings.Contains(a.body, `"no_work"`) {
		t.Errorf("a wait without work = %+v", a)
	}

	ctx, disconnect := context.WithCancel(context.Background())
	gone := claimNext(ctx, "gone", `{"wait_ms":60000}`)
	f.wantParked(1)
	disconnect()
	if a := <-gone; a.err == nil {
		t.Errorf("the disconnected request was answered: %+v", a)
	}
	f.wantParked(0)

	if _, err := f.store.Task.Writer.Exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('claim_next_max_wait_ms', '600000', 1)`); err != nil {
		t.Fatal(err)
	}
	waiting := claimNext(context.Background(), "long", `{"wait_ms":600000}`)
	f.wantParked(1)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Work","column":"ready"}`), http.StatusCreated)
	if a := <-waiting; a.err != nil || a.status != http.StatusOK || !strings.Contains(a.body, `"GJ-1"`) {
		t.Errorf("the waiting request = %+v", a)
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (d *deadlineRecorder) SetReadDeadline(at time.Time) error {
	d.read = at
	return nil
}

func (d *deadlineRecorder) SetWriteDeadline(at time.Time) error {
	d.write = at
	return nil
}

func TestALongerWaitExtendsTheDeadlines(t *testing.T) {
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	before := time.Now()
	extendDeadlines(rec, 10*time.Minute)
	if want := before.Add(10*time.Minute + 30*time.Second); rec.read.Before(want) || rec.write.Before(want) {
		t.Errorf("deadlines %v and %v, want at least %v", rec.read, rec.write, want)
	}
}

func TestClaimNextIsALongPoll(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, rt := range h.Routes() {
		if rt.Pattern == APIPrefix+"/boards/{key}/claim-next" && (rt.Method != http.MethodPost || rt.WriteTimeout != LongPollWriteTimeout || !rt.NeedsAuth()) {
			t.Errorf("route = %+v", rt)
		}
	}
}
