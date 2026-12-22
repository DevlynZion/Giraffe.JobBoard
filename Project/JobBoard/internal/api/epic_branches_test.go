package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestEpicBranchOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeEpic(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/epics", boardsAlice, `{"title":"Login"}`), http.StatusCreated)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T","epic":"GJ-E1"}`), http.StatusCreated)
	set := decodeEpic(t, f.call(http.MethodPut, APIPrefix+"/epics/GJ-E1/branch", boardsAlice, `{"branch":"epic/login"}`), http.StatusOK).Data
	if m := set.MergeTicket; set.Branch != "epic/login" || set.BaseBranch != "main" || m == nil || *m != (epicMergeTicketView{ID: "GJ-2", State: "waiting", WaitingFor: 1}) {
		t.Fatalf("epic = %+v, merge ticket %+v", set, set.MergeTicket)
	}
	for _, c := range []struct {
		name, method, path, account, payload, code string
		status                                     int
	}{
		{"agent", http.MethodPut, "/epics/GJ-E1/branch", boardsRobot, `{"branch":"x"}`, "forbidden", http.StatusForbidden},
		{"no branch", http.MethodPut, "/epics/GJ-E1/branch", boardsAlice, `{}`, "invalid_input", http.StatusBadRequest},
		{"a number", http.MethodPut, "/epics/GJ-E1/branch", boardsAlice, `{"branch":1}`, "invalid_input", http.StatusBadRequest},
		{"bad json", http.MethodPut, "/epics/GJ-E1/branch", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
		{"done while blocked", http.MethodPost, "/tickets/GJ-2/move", boardsAlice, `{"to":"done"}`, "blocked", http.StatusConflict},
		{"agent override", http.MethodPost, "/tickets/GJ-2/merge-override", boardsRobot, `{"to":"done","reason":"r"}`, "forbidden", http.StatusForbidden},
		{"override with bad json", http.MethodPost, "/tickets/GJ-2/merge-override", boardsAlice, `{`, "invalid_input", http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("answer = %d %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
	const override = `{"to":"closed","reason":"shipping early"}`
	asked := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/merge-override", boardsAlice, override)
	stepUp, _ := decodeErr(t, asked).Error.Details["step_up_id"].(string)
	if asked.Code != http.StatusForbidden || stepUp == "" {
		t.Fatalf("override = %d %s", asked.Code, asked.Body.String())
	}
	now := time.Now()
	res, err := f.store.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 1, ?, ?, ?)`,
		now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), stepUp, session); err != nil {
		t.Fatal(err)
	}
	rec := do(t, f.handler, http.MethodPost, APIPrefix+"/tickets/GJ-2/merge-override", body(override), map[string]string{
		testAccountHeader: boardsAlice, HeaderIdempotencyKey: "override", HeaderStepUp: stepUp, "Content-Type": "application/json",
	})
	if tk := decodeTicket(t, rec, http.StatusOK).Data; !tk.Closed || tk.CloseReason != "shipping early" {
		t.Errorf("overridden = %+v", tk)
	}
	if e := decodeEpic(t, f.call(http.MethodGet, APIPrefix+"/epics/GJ-E1", boardsRobot, ""), http.StatusOK).Data; e.State != "closed" || e.MergeTicket.State != "merged" {
		t.Errorf("epic = %+v", e)
	}
	decodeEpic(t, f.call(http.MethodPost, APIPrefix+"/epics/GJ-E1/reopen", boardsAlice, ""), http.StatusOK)
	if e := decodeEpic(t, f.call(http.MethodPut, APIPrefix+"/epics/GJ-E1/branch", boardsAlice, `{"branch":null}`), http.StatusOK).Data; e.Branch != "" || e.MergeTicket != nil {
		t.Errorf("without a branch = %+v", e)
	}
}
