package client

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestASingleAttemptLeavesTheRetriesToTheCaller(t *testing.T) {
	for _, tc := range []struct {
		name string
		step http.HandlerFunc
		want contract.Code
	}{
		{"lost response", dropConnection, contract.OutcomeUnknown},
		{"rate limited", refuse(contract.RateLimited, "Retry-After", "60"), contract.RateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeInstance(t, tc.step)
			c, w := newTestClient(t, f.URL)
			c.once = true
			_, err := c.SendHeartbeat(context.Background(), "s1")
			wantCode(t, err, tc.want)
			f.expect(t, 1)
			w.expect(t)
		})
	}
}

func TestAKeptConnectionCarriesEveryRequest(t *testing.T) {
	var opened atomic.Int64
	s := httptest.NewUnstartedServer(answer(http.StatusOK, `{"data":{"interval_ms":1}}`))
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	s.Start()
	t.Cleanup(s.Close)
	c, err := New(Options{Address: s.URL, Version: "1.0.0", SingleAttempt: true, KeepConnection: true})
	if err != nil {
		t.Fatal(err)
	}
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok || transport.IdleConnTimeout != 0 || !c.once {
		t.Fatalf("transport = %+v, once = %v; want a connection that never idles out", c.http.Transport, c.once)
	}
	t.Cleanup(transport.CloseIdleConnections)
	for range 3 {
		if _, err := c.SendHeartbeat(context.Background(), "s1"); err != nil {
			t.Fatal(err)
		}
	}
	if got := opened.Load(); got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
}
