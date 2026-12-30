package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEveryRegisteredAPIRouteIsDocumented(t *testing.T) {
	h, err := NewHandler(quietLogger(), Deps{})
	if err != nil {
		t.Fatal(err)
	}
	if missing := undocumentedRoutes(h.Routes(), h.doc); len(missing) > 0 {
		t.Fatalf("routes without an OpenAPI path in internal/api/openapi/<area>.yaml: %s", strings.Join(missing, ", "))
	}
}

func TestUndocumentedRoutesAreFound(t *testing.T) {
	doc := map[string]any{"paths": map[string]any{
		"/api/v1/boards/{board}": map[string]any{"get": map[string]any{}},
	}}
	noop := http.NotFoundHandler()
	routes := []Route{
		{Method: http.MethodGet, Pattern: "/api/v1/boards/{board}", Handler: noop},
		{Method: http.MethodPost, Pattern: "/api/v1/boards/{board}", Handler: noop},
		{Method: http.MethodGet, Pattern: "/api/v1/files/{path...}", Handler: noop},
		{Method: http.MethodGet, Pattern: "/healthz", Handler: noop},
	}
	got := undocumentedRoutes(routes, doc)
	want := []string{"GET /api/v1/files/{path}", "POST /api/v1/boards/{board}"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("undocumented = %v, want %v", got, want)
	}
}

func TestOpenAPIPath(t *testing.T) {
	cases := map[string]string{
		"/api/v1/boards/{board}":      "/api/v1/boards/{board}",
		"/api/v1/boards/{$}":          "/api/v1/boards",
		"/api/v1/files/{rest...}":     "/api/v1/files/{rest}",
		"/api/v1/boards/{b}/tickets/": "/api/v1/boards/{b}/tickets",
	}
	for in, want := range cases {
		if got := openapiPath(in); got != want {
			t.Errorf("openapiPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenAPIDocumentIsServed(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := do(t, h, http.MethodGet, APIPrefix+"/openapi.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi = %v", doc["openapi"])
	}
	paths := doc["paths"].(map[string]any)
	if _, ok := paths[APIPrefix+"/openapi.json"].(map[string]any)["get"]; !ok {
		t.Fatalf("paths = %v", paths)
	}
	ops := paths[APIPrefix+"/openapi.json"].(map[string]any)["get"].(map[string]any)
	if _, ok := ops["responses"].(map[string]any)["200"]; !ok {
		t.Fatalf("status keys must stay strings: %v", ops["responses"])
	}
	if _, ok := doc["components"].(map[string]any)["schemas"].(map[string]any)["Error"]; !ok {
		t.Fatal("base components lost")
	}
}

func TestHandlersServeTheSameOpenAPIDocument(t *testing.T) {
	first, _ := newTestHandler(t)
	second, err := NewHandler(quietLogger(), Deps{})
	if err != nil {
		t.Fatal(err)
	}
	if reflect.ValueOf(first.doc).Pointer() != reflect.ValueOf(second.doc).Pointer() {
		t.Error("the handlers hold separately parsed documents")
	}
	fresh, err := loadOpenAPI(openapiFragments())
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(fresh)
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]*Handler{"first": first, "second": second} {
		rec := do(t, h, http.MethodGet, APIPrefix+"/openapi.json", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", name, rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), want) {
			t.Errorf("%s: the served document differs from the embedded files", name)
		}
	}
}

const testBase = "openapi: 3.1.0\ninfo: {title: t, version: \"1\"}\npaths: {}\ncomponents:\n  schemas:\n    Error: {type: object}\n"

func TestFragmentsMerge(t *testing.T) {
	fsys := fstest.MapFS{
		"base.yaml":    {Data: []byte(testBase)},
		"boards.yaml":  {Data: []byte("paths:\n  /api/v1/boards:\n    get: {summary: list}\ncomponents:\n  schemas:\n    Board: {type: object}\n")},
		"tickets.yaml": {Data: []byte("paths:\n  /api/v1/boards:\n    post: {summary: create}\n  /api/v1/tickets:\n    get: {summary: list}\n")},
	}
	doc, err := loadOpenAPI(fsys)
	if err != nil {
		t.Fatal(err)
	}
	boards := doc["paths"].(map[string]any)["/api/v1/boards"].(map[string]any)
	if _, ok := boards["get"]; !ok {
		t.Fatal("get lost")
	}
	if _, ok := boards["post"]; !ok {
		t.Fatal("post lost")
	}
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	if _, ok := schemas["Board"]; !ok {
		t.Fatal("fragment schema lost")
	}
	if _, ok := schemas["Error"]; !ok {
		t.Fatal("base schema lost")
	}
}

func TestFragmentConflictsAreRefused(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"duplicate operation": {
			"base.yaml": {Data: []byte(testBase)},
			"a.yaml":    {Data: []byte("paths:\n  /api/v1/x:\n    get: {}\n")},
			"b.yaml":    {Data: []byte("paths:\n  /api/v1/x:\n    get: {}\n")},
		},
		"duplicate schema": {
			"base.yaml": {Data: []byte(testBase)},
			"a.yaml":    {Data: []byte("components:\n  schemas:\n    Error: {type: string}\n")},
		},
		"top-level key outside base": {
			"base.yaml": {Data: []byte(testBase)},
			"a.yaml":    {Data: []byte("info: {title: other}\n")},
		},
		"invalid yaml": {
			"base.yaml": {Data: []byte(testBase)},
			"a.yaml":    {Data: []byte("paths: [\n")},
		},
		"no base": {
			"a.yaml": {Data: []byte("paths: {}\n")},
		},
	}
	for name, fsys := range cases {
		if _, err := loadOpenAPI(fsys); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
