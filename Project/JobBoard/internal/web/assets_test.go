package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

var ownAssets = map[string]bool{"app.js": true, "app.css": true}

func TestAssetsAreServedByContentHash(t *testing.T) {
	f := newFixture(t)
	page := f.get("/").body
	for name, u := range f.site.assets.urls {
		content, err := fs.ReadFile(assetFiles, "assets/"+name)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		if !strings.Contains(u, "."+hex.EncodeToString(sum[:8])+".") {
			t.Errorf("%s is served at %s, without its hash", name, u)
		}
		got := f.call(http.MethodGet, u, "", nil)
		if got.status != http.StatusOK || got.body != string(content) {
			t.Errorf("%s: status %d, %d bytes, want %d", u, got.status, len(got.body), len(content))
		}
		wantType := "text/javascript; charset=utf-8"
		if strings.HasSuffix(name, ".css") {
			wantType = "text/css; charset=utf-8"
		}
		if h := got.header; h.Get("Content-Type") != wantType || h.Get("Cache-Control") != "public, max-age=31536000, immutable" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers %v", u, h)
		}
	}
	for _, name := range []string{"app.css", "app.js", "htmx.min.js"} {
		if !strings.Contains(page, `"`+f.site.assets.urls[name]+`"`) {
			t.Errorf("the page does not load %s", name)
		}
	}
	for _, path := range []string{"/assets/app.js", "/assets/app.0000000000000000.js", "/assets/"} {
		if got := f.call(http.MethodGet, path, "", nil); got.status != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, got.status)
		}
	}
}

func TestVendoredAssetsMatchTheirRecord(t *testing.T) {
	record, err := os.ReadFile("VENDORED.md")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile("(?m)^\\| `assets/([^`]+)` \\| \\S+ \\| \\d+\\.\\d+\\.\\d+ \\|.*`([0-9a-f]{64})` \\|$")
	recorded := map[string]string{}
	for _, m := range row.FindAllStringSubmatch(string(record), -1) {
		recorded[m[1]] = m[2]
	}
	entries, err := fs.ReadDir(assetFiles, "assets")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if ownAssets[name] {
			continue
		}
		content, err := fs.ReadFile(assetFiles, "assets/"+name)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		if got := hex.EncodeToString(sum[:]); recorded[name] != got {
			t.Errorf("%s has SHA-256 %s, VENDORED.md records %q", name, got, recorded[name])
		}
		delete(recorded, name)
	}
	if len(recorded) != 0 {
		t.Errorf("VENDORED.md lists files that are not there: %v", recorded)
	}
}

func TestBrokenFilesAreRefused(t *testing.T) {
	if _, err := loadAssets(fstest.MapFS{"assets/logo.exe": {Data: []byte("x")}}); err == nil {
		t.Error("an asset without a known content type was accepted")
	}
	for name, page := range map[string]string{"syntax error": `{{define "content"}}{{`, "unknown function": `{{define "content"}}{{nope}}{{end}}`} {
		files := fstest.MapFS{
			"templates/layout.html":     {Data: []byte(`{{define "layout"}}{{template "content" .}}{{end}}`)},
			"templates/partials/x.html": {Data: []byte(`{{define "x"}}{{end}}`)},
			"templates/pages/home.html": {Data: []byte(page)},
		}
		if _, err := parsePages(files, assetSet{}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := (assetSet{}).url("gone.js"); err == nil {
		t.Error("an unknown asset got a URL")
	}
}
