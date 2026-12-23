package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const ticketAnswer = `{"data":{"id":"GJ-1","title":"One","revision":3,"created_at":"2026-12-23T10:00:00.5Z"},"acted_as":"alice"}`

type seenRequest struct {
	method string
	target string
	header http.Header
	body   string
}

type fakeInstance struct {
	*httptest.Server
	mu    sync.Mutex
	seen  []seenRequest
	steps []http.HandlerFunc
}

func newFakeInstance(t *testing.T, steps ...http.HandlerFunc) *fakeInstance {
	t.Helper()
	f := &fakeInstance{steps: steps}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeInstance) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	step := f.steps[min(len(f.seen), len(f.steps)-1)]
	f.seen = append(f.seen, seenRequest{method: r.Method, target: r.URL.RequestURI(), header: r.Header.Clone(), body: string(raw)})
	f.mu.Unlock()
	step(w, r)
}

func (f *fakeInstance) requests() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func (f *fakeInstance) expect(t *testing.T, count int) []seenRequest {
	t.Helper()
	got := f.requests()
	if len(got) != count {
		t.Fatalf("the instance saw %d requests, want %d", len(got), count)
	}
	return got
}

func answer(status int, body string, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func dropConnection(http.ResponseWriter, *http.Request) {
	panic(http.ErrAbortHandler)
}

func refuse(code contract.Code, headers ...string) http.HandlerFunc {
	return answer(code.HTTPStatus(), `{"error":{"code":"`+string(code)+`","message":"no","details":{}}}`, headers...)
}

type waits struct {
	mu   sync.Mutex
	list []time.Duration
}

func (w *waits) sleep(ctx context.Context, d time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.list = append(w.list, d)
	return ctx.Err()
}

func (w *waits) expect(t *testing.T, want ...time.Duration) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Equal(w.list, want) {
		t.Errorf("waits = %v, want %v", w.list, want)
	}
}

func newTestClient(t *testing.T, address string) (*Client, *waits) {
	t.Helper()
	c, err := New(Options{Address: address, Token: "jbt_test", TokenSource: TokenFromStore, Version: "1.2.3", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	c.http.Transport = transport
	w := &waits{}
	c.sleep = w.sleep
	c.jitter = func(time.Duration) time.Duration { return 7 * time.Millisecond }
	return c, w
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	_ = asError(t, err, code)
}

func asError(t *testing.T, err error, code contract.Code) *Error {
	t.Helper()
	e, ok := err.(*Error)
	if !ok {
		t.Fatalf("error = %#v, want a *Error with code %s", err, code)
	}
	if e.Code != code {
		t.Fatalf("code = %s (%v), want %s", e.Code, err, code)
	}
	return e
}
