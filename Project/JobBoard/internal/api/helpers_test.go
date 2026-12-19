package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testItem struct {
	Name string `json:"name"`
}

func testRoutes(r *Router) {
	r.Post(APIPrefix+"/test/items", func(w http.ResponseWriter, req *http.Request) {
		var item testItem
		if err := DecodeJSON(req, &item); err != nil {
			WriteError(w, req, err)
			return
		}
		WriteActed(w, http.StatusCreated, item, "alice")
	})
	r.Put(APIPrefix+"/test/items/{id}", func(w http.ResponseWriter, req *http.Request) {
		WriteActed(w, http.StatusOK, req.PathValue("id"), "alice")
	})
	r.Patch(APIPrefix+"/test/items/{id}", func(w http.ResponseWriter, req *http.Request) {
		WriteActed(w, http.StatusOK, req.PathValue("id"), "alice")
	})
	r.Delete(APIPrefix+"/test/items/{id}", func(w http.ResponseWriter, req *http.Request) {
		WriteActed(w, http.StatusOK, req.PathValue("id"), "alice")
	})
	r.Get(APIPrefix+"/test/items", func(w http.ResponseWriter, _ *http.Request) {
		WriteData(w, http.StatusOK, []testItem{{Name: "one"}})
	})
	r.Get(APIPrefix+"/test/panic", func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})
}

func newTestHandler(t *testing.T, extra ...func(*Router)) (*Handler, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	regs := append(registered(), testRoutes)
	regs = append(regs, extra...)
	h, err := buildHandler(NewLogger(logs, true), Deps{}, openapiFragments(), regs)
	if err != nil {
		t.Fatalf("buildHandler: %v", err)
	}
	h.authn = allowAll{}
	return h, logs
}

func do(t *testing.T, h http.Handler, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type decodedError struct {
	Error struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) decodedError {
	t.Helper()
	var e decodedError
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body %q: %v", rec.Body.String(), err)
	}
	if e.Error.Details == nil {
		t.Fatalf("error body %q has no details object", rec.Body.String())
	}
	return e
}

func withKey(extra ...string) map[string]string {
	h := map[string]string{HeaderIdempotencyKey: "key-1", "Content-Type": "application/json"}
	for i := 0; i+1 < len(extra); i += 2 {
		h[extra[i]] = extra[i+1]
	}
	return h
}

func quietLogger() *slog.Logger {
	return NewLogger(io.Discard, false)
}

func body(s string) io.Reader {
	return strings.NewReader(s)
}

type allowAll struct{}

func (allowAll) Authenticate(*http.Request) (auth.Principal, error) {
	return auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", TokenID: 1, Scope: auth.ScopeFull}, nil
}
