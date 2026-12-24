package tui

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestAChangeReloadsOnlyTheColumnsItTouches(t *testing.T) {
	const all = "tickets backlog,ready,in_progress,review"
	for _, tc := range []struct{ name, entity, change, want string }{
		{"title edit", "ticket", `{"id":"GJ-2","title":"New"}`, "tickets ready"},
		{"move", "ticket", `{"id":"GJ-2","column":"in_progress"}`, "tickets ready,in_progress"},
		{"claim", "claim", `{"id":"GJ-3","claim":{"holder":"alice"}}`, "tickets in_progress"},
		{"move to done may unblock others", "ticket", `{"id":"GJ-4","column":"done"}`, all},
		{"close may unblock others", "ticket", `{"id":"GJ-4","closed":true}`, all},
		{"epic change may block its merge ticket", "ticket", `{"id":"GJ-4","epic":null}`, all},
		{"new ticket", "ticket", `{"id":"GJ-9","column":"ready"}`, all},
		{"pull request sync", "pull_request", `{"state":"merged"}`, all},
		{"unreadable change", "ticket", `[]`, "board; " + all},
		{"board", "board", `{"name":"New"}`, "board; " + all},
		{"clear-out", "board", `{"clearout.run":{"clearout":1}}`, "board; " + all},
		{"unassigned with the account's disabling", "ticket", `{"assignee":null,"revision":4}`, all},
		{"epic", "epic", `{"id":"GJ-E1"}`, ""},
		{"comment", "comment", `{"id":7,"ticket":"GJ-2"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, oneInEach())
			h.requests()
			h.event(tc.entity, tc.change)
			h.wantRequests("")
			if tc.want == "" {
				if len(h.timers) != 0 {
					t.Errorf("a reload is planned: %+v", h.timers)
				}
				return
			}
			h.fire()
			h.wantRequests(tc.want)
			h.wantWritable(true)
		})
	}
}

func TestALiveMoveIsShown(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.tickets[1].Column = "in_progress"
	h.api.tickets[1].Holder = &client.Person{Name: "claude@x", Kind: "agent"}
	h.event("ticket", `{"id":"GJ-2","column":"in_progress"}`)
	h.fire()
	h.want("Ready (0)", "In Progress (2)", "held by claude@x (agent)")
}

func TestATicketSeenInItsNewColumnLeavesTheOldOne(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.tickets[0].Column = "ready"
	h.event("ticket", `{"id":"GJ-2","title":"New"}`)
	h.fire()
	h.want("Backlog (0)", "Ready (2)")
}

func TestManyChangesAreLoadedTogether(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.requests()
	h.m.live.loadedAt = testNow.Add(-time.Hour)
	h.event("ticket", `{"id":"GJ-2"}`)
	h.event("ticket", `{"id":"GJ-3"}`)
	if len(h.timers) != 1 {
		t.Fatalf("timers = %+v, want one", h.timers)
	}
	if delay := h.fire(); delay != collectChanges {
		t.Errorf("the first load waits %v, want %v", delay, collectChanges)
	}
	h.wantRequests("tickets ready,in_progress")
	h.event("ticket", `{"id":"GJ-2"}`)
	if delay := h.fire(); delay != loadInterval {
		t.Errorf("the next load waits %v, want %v", delay, loadInterval)
	}
}

func TestAChangeDuringALoadIsLoadedAfterIt(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.m.live.dirty.columns["ready"] = true
	running := h.m.load()
	h.event("ticket", `{"id":"GJ-3"}`)
	h.requests()
	h.fire()
	h.wantRequests("")
	h.run(running)
	h.wantRequests("tickets ready")
	h.fire()
	h.wantRequests("tickets in_progress")
}

func TestANewBoardKeyIsUsedFromThenOn(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.event("board", `{"key":"NEW"}`)
	h.api.fail["board"] = lost
	h.fire()
	if key := h.m.board.Key; key != "NEW" {
		t.Errorf("the board is read with the key %q", key)
	}
}

func TestARefreshEventReloadsEverything(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.requests()
	h.arrive(client.BoardEvent{Name: "later"})
	if len(h.timers) != 0 {
		t.Errorf("an unknown event plans a reload: %+v", h.timers)
	}
	h.arrive(client.BoardEvent{Name: client.EventRefresh, ID: "9"})
	h.fire()
	h.wantRequests("board; tickets backlog,ready,in_progress,review")
	if h.m.live.lastID != "9" {
		t.Errorf("last ID = %q", h.m.live.lastID)
	}
}

func TestALostConnectionBlocksWritesUntilEverythingIsReadAgain(t *testing.T) {
	for name, err := range map[string]error{
		"network error": lost,
		"500":           answered(http.StatusInternalServerError, contract.Internal),
		"maintenance":   answered(http.StatusServiceUnavailable, contract.Maintenance),
		"408":           answered(http.StatusRequestTimeout, contract.ConnectionError),
		"429":           answered(http.StatusTooManyRequests, contract.RateLimited),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, oneInEach())
			h.api.details["GJ-1"] = client.Ticket{ID: "GJ-1", Title: "One", Column: "backlog"}
			h.open("GJ-1")
			h.event("comment", `{"ticket":"GJ-2"}`)
			h.wantWritable(true)
			h.requests()
			h.drop(err)
			h.wantWritable(false)
			h.want("Connection lost", "Changes are disabled", "One")

			h.api.tickets[0].Title = "Changed meanwhile"
			retry := h.timers[0]
			h.timers = nil
			opened := h.m.handle(retry.msg)()
			h.wantRequests("events 7")
			h.wantWritable(false)
			_, load := h.m.Update(opened)
			h.wantWritable(false)
			h.want("Connection lost")
			h.run(load)
			h.wantRequests("board; tickets backlog,ready,in_progress,review; ticket GJ-1; history GJ-1")
			h.wantWritable(true)
			h.wantNot("Connection lost")
			h.keys("esc")
			h.want("Changed meanwhile")
		})
	}
}

func TestWritesWaitForTheTicketTooAfterAReconnect(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.open("GJ-1")
	h.drop(lost)
	h.m.Update(h.m.connect()())
	h.m.live.loading, h.m.detail.loading = true, true
	h.m.Update(boardLoadedMsg{gen: h.m.live.gen})
	h.wantWritable(false)
	h.m.Update(detailLoadedMsg{gen: h.m.live.gen, request: h.m.detail.request})
	h.wantWritable(true)
}

func TestRetriesBackOffAndStartOverOnceConnected(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["events"] = lost
	h.drop(lost)
	for _, want := range []int{4, 8, 16, 32, 60, 60} {
		if delay := h.fire(); delay != time.Duration(want)*time.Second {
			t.Errorf("waited %v, want %ds", delay, want)
		}
	}
	h.api.fail["events"] = &client.Error{Code: contract.RateLimited, Status: 429, Details: client.Details{RetryAfterMS: 90000}}
	h.fire()
	if delay := h.timers[0].delay; delay != 90*time.Second {
		t.Errorf("waited %v, want the 90 s the instance asked for", delay)
	}
	delete(h.api.fail, "events")
	h.fire()
	h.wantWritable(true)
	h.drop(lost)
	if delay := h.timers[0].delay; delay != 4*time.Second {
		t.Errorf("after a good connection it waited %v, want 4s", delay)
	}
}

func TestAFailedReloadIsALostConnection(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["tickets"] = answered(http.StatusBadGateway, contract.ConnectionError)
	stream := h.api.stream
	h.event("ticket", `{"id":"GJ-2"}`)
	h.fire()
	h.wantWritable(false)
	h.want("Connection lost", "GJ-2")
	if !stream.closed {
		t.Error("the old stream is still open")
	}
}

func TestLosingTheBoardStopsTheRetries(t *testing.T) {
	const gone = "Board GJ is no longer available to you."
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"404", answered(404, contract.NotFound), gone},
		{"403", answered(403, contract.Forbidden), gone},
		{"410", answered(410, "gone"), gone},
		{"signed out", answered(401, contract.IdentityNotResolved), "You are no longer signed in"},
		{"disabled", answered(403, contract.AccountDisabled), "Your account is disabled."},
		{"too old", answered(426, contract.ClientTooOld), "too old"},
		{"another refusal", answered(400, contract.InvalidInput), "refused to show the board"},
		{"unknown error", errors.New("broken"), "refused to show the board"},
	} {
		for _, from := range []string{"events", "tickets", "board"} {
			t.Run(tc.name+" from "+from, func(t *testing.T) {
				h := newHarness(t, oneInEach())
				h.api.fail[from] = tc.err
				if from == "events" {
					h.drop(tc.err)
				} else {
					h.keys("r")
				}
				h.want(tc.want, "read-only", "Press r to")
				h.wantNot("Connection lost")
				h.wantWritable(false)
				if len(h.timers) != 0 {
					t.Errorf("a retry is planned: %+v", h.timers)
				}
				delete(h.api.fail, from)
				h.keys("r")
				h.wantWritable(true)
				h.wantNot(tc.want)
			})
		}
	}
}

func TestMessagesOfAnEarlierConnectionAreIgnored(t *testing.T) {
	h := newHarness(t, oneInEach())
	old := h.m.live.gen
	h.drop(lost)
	h.timers = nil
	late := &fakeStream{}
	h.send(streamOpenedMsg{gen: old, stream: late})
	h.send(eventMsg{gen: old, event: client.BoardEvent{Name: client.EventRefresh}})
	h.send(boardLoadedMsg{gen: old, columns: []string{"ready"}})
	h.send(detailLoadedMsg{gen: old})
	h.send(lostMsg{gen: old, err: answered(404, contract.NotFound)})
	h.send(flushMsg{gen: old})
	h.send(retryMsg{gen: old})
	if !late.closed {
		t.Error("the late stream is still open")
	}
	h.want("GJ-2", "Connection lost")
	h.wantWritable(false)
	if len(h.timers) != 0 {
		t.Errorf("timers = %+v", h.timers)
	}
}
