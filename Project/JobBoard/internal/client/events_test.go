package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func streaming(chunks ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, chunk)
			_ = http.NewResponseController(w).Flush()
		}
	}
}

func openStream(t *testing.T, c *Client, lastID string) *EventStream {
	t.Helper()
	s, err := c.Events(context.Background(), "GJ", lastID)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestEventsAreReadOneByOne(t *testing.T) {
	f := newFakeInstance(t, streaming("retry: 1500\n\n", ": keep-alive\n\n", "event: change\ndata: {\"seq\":4,\"at\":\"2026-12-24T10:00:00Z\",\"entity\":\"ticket\",\"entity_id\":9,\"change\":{\"id\":\"GJ-1\"}}\n\n",
		"event: change\nid: 5\nda", "ta: {\"seq\":5,\"entity\":\"claim\",\ndata: \"change\":{}}\n\nevent: refresh\nid: 8\ndata: {\"seq\":8}\n\n", "event: change\ndata: {\"seq\":9}\n"))
	c, _ := newTestClient(t, f.URL)
	s := openStream(t, c, "3")
	for _, want := range []string{`change "" 4 ticket 9 {"id":"GJ-1"}`, `change "5" 5 claim 0 {}`, `refresh "8" 8  0 null`} {
		e, err := s.Next()
		if got := fmt.Sprintf("%s %q %d %s %d %s", e.Name, e.ID, e.Seq, e.Entity, e.EntityID, e.Change); err != nil || got != want {
			t.Errorf("event = %s, %v, want %s", got, err, want)
		}
	}
	_, err := s.Next()
	if e := asError(t, err, contract.ConnectionError); !errors.Is(err, io.EOF) || !e.ConnectionLost() {
		t.Errorf("end = %v, want a lost connection", err)
	}
	request := f.expect(t, 1)[0]
	if request.target != "/api/v1/boards/GJ/events" || request.header.Get("Accept") != "text/event-stream" || request.header.Get(HeaderLastEventID) != "3" || request.header.Get("Authorization") != "Bearer jbt_test" {
		t.Errorf("request = %+v", request)
	}
}

func TestAnUnreadableEventIsALostConnection(t *testing.T) {
	c, _ := newTestClient(t, newFakeInstance(t, streaming("event: change\ndata: nonsense\n\n")).URL)
	_, err := openStream(t, c, "").Next()
	if !asError(t, err, contract.ConnectionError).ConnectionLost() {
		t.Errorf("error = %v", err)
	}
}

func TestASilentEventStreamEnds(t *testing.T) {
	release := make(chan struct{})
	hold := func(before http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			before(w, r)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}
	defer close(release)
	c, _ := newTestClient(t, newFakeInstance(t, hold(streaming(": hello\n\n")), hold(func(http.ResponseWriter, *http.Request) {})).URL)
	c.silence = 50 * time.Millisecond
	_, err := openStream(t, c, "").Next()
	if !asError(t, err, contract.ConnectionError).ConnectionLost() {
		t.Errorf("silent stream = %v", err)
	}
	_, err = c.Events(context.Background(), "GJ", "")
	if !asError(t, err, contract.ConnectionError).ConnectionLost() {
		t.Errorf("no answer = %v", err)
	}
}

func TestClosingTheStreamEndsNext(t *testing.T) {
	c, _ := newTestClient(t, newFakeInstance(t, func(w http.ResponseWriter, r *http.Request) {
		streaming(": hello\n\n")(w, r)
		<-r.Context().Done()
	}).URL)
	s := openStream(t, c, "")
	ended := make(chan error, 1)
	go func() {
		_, err := s.Next()
		ended <- err
	}()
	s.Close()
	select {
	case err := <-ended:
		if err == nil {
			t.Error("Next returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Next still waits after Close")
	}
}

func TestWhichRefusalsAreALostConnection(t *testing.T) {
	for _, tc := range []struct {
		name string
		step http.HandlerFunc
		code contract.Code
		lost bool
	}{
		{"not found", refuse(contract.NotFound), contract.NotFound, false},
		{"forbidden", refuse(contract.Forbidden), contract.Forbidden, false},
		{"gone", answer(http.StatusGone, `{"error":{"code":"gone"}}`), "gone", false},
		{"signed out", refuse(contract.IdentityNotResolved), contract.IdentityNotResolved, false},
		{"404 of another server", answer(http.StatusNotFound, "no such page"), contract.ConnectionError, false},
		{"rate limited", refuse(contract.RateLimited), contract.RateLimited, true},
		{"timeout", answer(http.StatusRequestTimeout, ""), contract.ConnectionError, true},
		{"internal", refuse(contract.Internal), contract.Internal, true},
		{"maintenance", refuse(contract.Maintenance), contract.Maintenance, true},
		{"502 of a proxy", answer(http.StatusBadGateway, "bad gateway"), contract.ConnectionError, true},
		{"dropped", dropConnection, contract.ConnectionError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newTestClient(t, newFakeInstance(t, tc.step).URL)
			c.once = true
			_, err := c.Events(context.Background(), "GJ", "")
			if got := asError(t, err, tc.code).ConnectionLost(); got != tc.lost {
				t.Errorf("events: lost = %v, want %v (%v)", got, tc.lost, err)
			}
			_, err = c.Ticket(context.Background(), "GJ-1")
			if got := asError(t, err, tc.code).ConnectionLost(); got != tc.lost {
				t.Errorf("ticket: lost = %v, want %v (%v)", got, tc.lost, err)
			}
		})
	}
}

func TestEventsRenewTheTokenOfADisabledAgentOnce(t *testing.T) {
	f := newFakeInstance(t, refuse(contract.AccountDisabled), streaming("event: refresh\ndata: {}\n\n"), refuse(contract.AccountDisabled))
	c, _ := newTestClient(t, f.URL)
	c.renew = func(context.Context) (string, error) { return "jbt_new", nil }
	if e, err := openStream(t, c, "").Next(); err != nil || e.Name != EventRefresh {
		t.Errorf("event = %+v, %v", e, err)
	}
	if got := f.expect(t, 2)[1].header.Get("Authorization"); got != "Bearer jbt_new" {
		t.Errorf("second request used %q", got)
	}
	_, err := c.Events(context.Background(), "GJ", "")
	wantCode(t, err, contract.AccountDisabled)
	f.expect(t, 4)
}
