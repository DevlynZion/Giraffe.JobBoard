package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func TestHealthz(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodGet, "/healthz", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["status"] != "ok" {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type = %q", ct)
	}
}

func TestVersionHeadersOnEveryResponse(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, target := range []string{"/healthz", APIPrefix + "/no-such-thing", APIPrefix + "/test/items"} {
		rec := do(t, h, http.MethodGet, target, nil, nil)
		if got := rec.Header().Get(HeaderMinClientVersion); got != MinClientVersion {
			t.Errorf("%s: min version header = %q", target, got)
		}
		if got := rec.Header().Get(HeaderRecommendedClientVersion); got != RecommendedClientVersion {
			t.Errorf("%s: recommended version header = %q", target, got)
		}
	}
}

func TestWriteSuccessEnvelopeHasActedAs(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), withKey())
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data    testItem `json:"data"`
		ActedAs string   `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Name != "x" || got.ActedAs != "alice" {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestReadEnvelopeHasOnlyData(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, nil)
	var got map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["data"]; !ok || len(got) != 1 {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestMissingIdempotencyKeyOnWrites(t *testing.T) {
	h, _ := newTestHandler(t)
	cases := []struct{ method, target string }{
		{http.MethodPost, APIPrefix + "/test/items"},
		{http.MethodPut, APIPrefix + "/test/items/1"},
		{http.MethodPatch, APIPrefix + "/test/items/1"},
		{http.MethodDelete, APIPrefix + "/test/items/1"},
	}
	for _, c := range cases {
		for _, key := range []string{"", "   "} {
			headers := map[string]string{"Content-Type": "application/json"}
			if key != "" {
				headers[HeaderIdempotencyKey] = key
			}
			rec := do(t, h, c.method, c.target, body(`{"name":"x"}`), headers)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s %s key %q: status = %d", c.method, c.target, key, rec.Code)
			}
			e := decodeErr(t, rec)
			if e.Error.Code != string(contract.InvalidInput) || e.Error.Details["field"] != HeaderIdempotencyKey {
				t.Fatalf("%s %s: body = %s", c.method, c.target, rec.Body.String())
			}
		}
	}
}

func TestInvalidIdempotencyKeys(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, key := range []string{strings.Repeat("k", MaxIdempotencyKeyLength+1), "has space", "tab\tkey", "caf\u00e9"} {
		rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), withKey(HeaderIdempotencyKey, key))
		if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Error.Code != string(contract.InvalidInput) {
			t.Fatalf("key %q: status = %d body %s", key, rec.Code, rec.Body.String())
		}
	}
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), withKey(HeaderIdempotencyKey, strings.Repeat("k", MaxIdempotencyKeyLength)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("longest key: status = %d", rec.Code)
	}
}

func TestIdempotencyKeyAccessor(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set(HeaderIdempotencyKey, " abc-123 ")
	if got := IdempotencyKey(req); got != "abc-123" {
		t.Fatalf("IdempotencyKey = %q", got)
	}
}

func TestReadsNeedNoIdempotencyKey(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestOversizeBodyByContentLength(t *testing.T) {
	h, _ := newTestHandler(t)
	big := `{"name":"` + strings.Repeat("a", MaxRequestBody) + `"}`
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(big), withKey())
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d", rec.Code)
	}
	if e := decodeErr(t, rec); e.Error.Code != string(contract.TooLarge) {
		t.Fatalf("code = %s", e.Error.Code)
	}
}

func TestOversizeBodyWithoutContentLength(t *testing.T) {
	h, _ := newTestHandler(t)
	big := `{"name":"` + strings.Repeat("a", MaxRequestBody) + `"}`
	req := httptest.NewRequest(http.MethodPost, APIPrefix+"/test/items", io.NopCloser(strings.NewReader(big)))
	req.ContentLength = -1
	for k, v := range withKey() {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || decodeErr(t, rec).Error.Code != string(contract.TooLarge) {
		t.Fatalf("status = %d body %.200s", rec.Code, rec.Body.String())
	}
}

func TestBodyAtTheLimitIsAccepted(t *testing.T) {
	h, _ := newTestHandler(t)
	prefix, suffix := `{"name":"`, `"}`
	exact := prefix + strings.Repeat("a", MaxRequestBody-len(prefix)-len(suffix)) + suffix
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(exact), withKey())
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestDecodeJSONRejectsBadBodies(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, b := range []string{"", "{", `{"name":"x"} {"name":"y"}`, `{"name":5}`, `[]`} {
		rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(b), withKey())
		if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Error.Code != string(contract.InvalidInput) {
			t.Fatalf("body %q: status = %d %s", b, rec.Code, rec.Body.String())
		}
	}
}

func TestClientTooOldOnWrites(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), withKey(HeaderClientVersion, "0.0.9"))
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("status = %d", rec.Code)
	}
	if e := decodeErr(t, rec); e.Error.Code != string(contract.ClientTooOld) {
		t.Fatalf("code = %s", e.Error.Code)
	}
	rec = do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), map[string]string{HeaderClientVersion: "0.0.9"})
	if e := decodeErr(t, rec); e.Error.Code != string(contract.ClientTooOld) {
		t.Fatalf("version is checked before the request key: code = %s", e.Error.Code)
	}
}

func TestClientVersionAllowedCases(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, v := range []string{"", MinClientVersion, "v" + MinClientVersion, "0.2.0", "1.0.0", "dev", "v0.1.0-3-gabcdef"} {
		headers := withKey()
		if v != "" {
			headers[HeaderClientVersion] = v
		}
		rec := do(t, h, http.MethodPost, APIPrefix+"/test/items", body(`{"name":"x"}`), headers)
		if rec.Code != http.StatusCreated {
			t.Fatalf("version %q: status = %d %s", v, rec.Code, rec.Body.String())
		}
	}
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/items", nil, map[string]string{HeaderClientVersion: "0.0.1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("an old client may still read: status = %d", rec.Code)
	}
}

func TestParseAndCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v0.1.0", "0.1", 0},
		{"0.0.9", "0.1.0", -1},
		{"0.10.0", "0.9.0", 1},
		{"1", "0.99.99", 1},
		{"1.2.3-rc.1", "1.2.3", 0},
		{"1.2.3+build", "1.2.4", -1},
	}
	for _, c := range cases {
		a, ok := parseVersion(c.a)
		b, ok2 := parseVersion(c.b)
		if !ok || !ok2 {
			t.Fatalf("parse %q or %q failed", c.a, c.b)
		}
		if got := compareVersions(a, b); got != c.want {
			t.Errorf("compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	for _, bad := range []string{"", "dev", "1.2.3.4", "a.b.c", "1..2", "-1.0.0"} {
		if _, ok := parseVersion(bad); ok {
			t.Errorf("parseVersion(%q) succeeded", bad)
		}
	}
}

func TestErrorMappingTable(t *testing.T) {
	for _, entry := range contract.Table() {
		if entry.Code == contract.OK {
			continue
		}
		t.Run(string(entry.Code), func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			err := fmt.Errorf("wrapped: %w", errs.New(entry.Code, "msg for "+string(entry.Code)))
			WriteError(rec, req, err)
			if rec.Code != entry.HTTPStatus {
				t.Fatalf("status = %d, want %d", rec.Code, entry.HTTPStatus)
			}
			e := decodeErr(t, rec)
			if e.Error.Code != string(entry.Code) {
				t.Fatalf("code = %s", e.Error.Code)
			}
			if entry.Code != contract.Internal && !strings.Contains(e.Error.Message, "msg for") {
				t.Fatalf("message = %q", e.Error.Message)
			}
		})
	}
}

func TestUnknownErrorIsInternalAndNotLeaked(t *testing.T) {
	logs := &syncBuffer{}
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(withLogger(req.Context(), NewLogger(logs, true)))
	rec := httptest.NewRecorder()
	WriteError(rec, req, errors.New("database at C:/secret/path exploded"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	e := decodeErr(t, rec)
	if e.Error.Code != string(contract.Internal) || strings.Contains(e.Error.Message, "secret") {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if !strings.Contains(logs.String(), "exploded") {
		t.Fatalf("internal error was not logged: %s", logs.String())
	}
}

func TestErrorDetailsAndRetryAfter(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	WriteError(rec, req, errs.With(errs.ErrRateLimited, errs.Details{RetryAfter: 1500 * time.Millisecond}))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("status = %d retry-after = %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if got := decodeErr(t, rec).Error.Details["retry_after_seconds"]; got != float64(2) {
		t.Fatalf("retry_after_seconds = %v", got)
	}

	rec = httptest.NewRecorder()
	WriteError(rec, req, errs.With(errs.ErrBlocked, errs.Details{Blockers: []int64{3, 5}, Holder: "bob", Field: "f", Reason: "why"}))
	d := decodeErr(t, rec).Error.Details
	if fmt.Sprint(d["blockers"]) != "[3 5]" || d["holder"] != "bob" || d["field"] != "f" || d["reason"] != "why" {
		t.Fatalf("details = %v", d)
	}
}

func TestUnknownAPIPathIsJSONNotFound(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodGet, APIPrefix+"/nothing/here", nil, nil)
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Error.Code != string(contract.NotFound) {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
}

func TestPanicBecomesInternal(t *testing.T) {
	h, logs := newTestHandler(t)
	rec := do(t, h, http.MethodGet, APIPrefix+"/test/panic", nil, nil)
	if rec.Code != http.StatusInternalServerError || decodeErr(t, rec).Error.Code != string(contract.Internal) {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "handler panic") {
		t.Fatalf("panic not logged: %s", logs.String())
	}
}

func TestAccessLogLine(t *testing.T) {
	h, logs := newTestHandler(t)
	do(t, h, http.MethodGet, "/healthz", nil, map[string]string{HeaderClientVersion: "0.3.0"})
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(logs.String())), &line); err != nil {
		t.Fatalf("log %q: %v", logs.String(), err)
	}
	if line["msg"] != "request" || line["method"] != "GET" || line["path"] != "/healthz" || line["status"] != float64(200) || line["client_version"] != "0.3.0" {
		t.Fatalf("log line = %v", line)
	}
}

func TestDuplicateRouteIsRefused(t *testing.T) {
	dup := func(r *Router) {
		r.Get(APIPrefix+"/dup", func(http.ResponseWriter, *http.Request) {})
		r.Get(APIPrefix+"/dup", func(http.ResponseWriter, *http.Request) {})
	}
	if _, err := buildHandler(quietLogger(), Deps{}, openapiFragments(), []func(*Router){dup}); err == nil {
		t.Fatal("duplicate route accepted")
	}
}

func TestRouteNeedsMethodPatternAndHandler(t *testing.T) {
	r := &Router{}
	r.Handle(Route{Pattern: "/x", Handler: http.NotFoundHandler()})
	if r.err == nil {
		t.Fatal("route without a method accepted")
	}
}

func TestWrongMethodUnderAPIIsJSONNotFound(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodPost, APIPrefix+"/openapi.json", body(`{}`), withKey())
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Error.Code != string(contract.NotFound) {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
}
