package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoopbackHosts(t *testing.T) {
	ok := map[string]string{
		"":          "127.0.0.1,::1",
		"localhost": "127.0.0.1,::1",
		"127.0.0.1": "127.0.0.1",
		"::1":       "::1",
		"[::1]":     "::1",
	}
	for in, want := range ok {
		got, err := LoopbackHosts(in)
		if err != nil || strings.Join(got, ",") != want {
			t.Errorf("LoopbackHosts(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"0.0.0.0", "::", "192.168.1.10", "10.0.0.1", "example.com", "fe80::1%eth0", "jobboard.local"} {
		_, err := LoopbackHosts(in)
		if !errors.Is(err, ErrNetworkListen) {
			t.Errorf("LoopbackHosts(%q) err = %v", in, err)
		}
	}
}

func TestNonLoopbackBindIsRefused(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "192.168.1.10"} {
		srv, err := New(Options{Host: host, Port: 0, Logger: quietLogger()})
		if srv != nil || !errors.Is(err, ErrNetworkListen) {
			t.Fatalf("host %s: server %v err %v", host, srv, err)
		}
		if !strings.Contains(err.Error(), "network listening needs the Team profile, which is on hold") {
			t.Fatalf("message = %q", err.Error())
		}
	}
}

func startServer(t *testing.T, opts Options, h http.Handler) *Server {
	t.Helper()
	srv, err := newServer(opts, h)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return srv
}

func TestSoloServerListensOnLoopbackOnly(t *testing.T) {
	srv, err := New(Options{Port: 0, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	addrs := srv.Addrs()
	if len(addrs) == 0 {
		t.Fatal("no listeners")
	}
	for _, a := range addrs {
		tcp := a.(*net.TCPAddr)
		if !tcp.IP.IsLoopback() || tcp.Port != srv.Port() {
			t.Fatalf("listener %v is not loopback on port %d", a, srv.Port())
		}
	}
	resp, err := http.Get("http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port())) + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"ok"`) {
		t.Fatalf("healthz = %d %s", resp.StatusCode, b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Serve after Shutdown = %v", err)
	}
}

func TestDefaultTimeoutsAreSet(t *testing.T) {
	srv, err := New(Options{Host: "127.0.0.1", Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if srv.http.ReadHeaderTimeout != DefaultTimeouts.ReadHeader || srv.http.ReadTimeout != DefaultTimeouts.Read ||
		srv.http.WriteTimeout != DefaultTimeouts.Write || srv.http.IdleTimeout != DefaultTimeouts.Idle {
		t.Fatalf("timeouts = %+v", srv.http)
	}
	if DefaultTimeouts.Write >= LongPollWait || LongPollWriteTimeout <= LongPollWait {
		t.Fatal("long polls must outlast the default write timeout")
	}
}

func TestLongPollAndStreamOutliveServerTimeouts(t *testing.T) {
	const wait = 600 * time.Millisecond
	slow := func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(wait)
		WriteData(w, http.StatusOK, "late")
	}
	h, _ := newTestHandler(t, func(r *Router) {
		r.LongPoll(http.MethodGet, APIPrefix+"/test/poll", slow)
		r.EventStream(APIPrefix+"/test/stream", slow)
		r.Get(APIPrefix+"/test/slow", slow)
	})
	short := Timeouts{ReadHeader: 200 * time.Millisecond, Read: 200 * time.Millisecond, Write: 200 * time.Millisecond, Idle: time.Second}
	srv := startServer(t, Options{Host: "127.0.0.1", Logger: quietLogger(), Timeouts: short}, h)
	base := "http://127.0.0.1:" + strconv.Itoa(srv.Port())
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

	for _, p := range []string{"/test/poll", "/test/stream"} {
		resp, err := client.Get(base + APIPrefix + p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), "late") {
			t.Fatalf("%s: %d %s", p, resp.StatusCode, b)
		}
	}

	resp, err := client.Get(base + APIPrefix + "/test/slow")
	if err == nil {
		b, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr == nil && strings.Contains(string(b), "late") {
			t.Fatal("an ordinary route outlived the server write timeout, so this test proves nothing")
		}
	}
}
