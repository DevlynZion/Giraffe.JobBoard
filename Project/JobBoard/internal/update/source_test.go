package update

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const linuxArchive = "jobboard_1.2.0_linux_arm64.tar.gz"

func TestDownloadGivesTheProgramOfThisPlatform(t *testing.T) {
	for goos, publish := range map[string]func(f *fakeRelease){
		"linux":   func(f *fakeRelease) { f.publish(linuxArchive, tarGz(t, "jobboard", "new")) },
		"darwin":  func(f *fakeRelease) { f.publish("jobboard_1.2.0_darwin_arm64.tar.gz", tarGz(t, "jobboard", "new")) },
		"windows": func(f *fakeRelease) { f.publish("jobboard_1.2.0_windows_arm64.zip", zipped(t, "jobboard.exe", "new")) },
	} {
		t.Run(goos, func(t *testing.T) {
			f := newFakeRelease(t, goos)
			publish(f)
			if program, err := f.install(); err != nil || string(program) != "new" {
				t.Errorf("program = %q, %v", program, err)
			}
		})
	}
}

func TestDownloadRefusesWhatItCannotVerify(t *testing.T) {
	otherKey, _ := newKey(t)
	for name, tc := range map[string]struct {
		change func(f *fakeRelease)
		is     error
		text   string
	}{
		"signature of another key":             {func(f *fakeRelease) { f.files[signatureName] = f.sign(otherKey, f.files[sumsName]) }, ErrSignature, ""},
		"signature of another text":            {func(f *fakeRelease) { f.files[signatureName] = f.sign(f.key, []byte("other")) }, ErrSignature, ""},
		"signature is not base64":              {func(f *fakeRelease) { f.files[signatureName] = []byte("%%%") }, ErrSignature, ""},
		"empty signature":                      {func(f *fakeRelease) { f.files[signatureName] = nil }, ErrSignature, ""},
		"no signature":                         {func(f *fakeRelease) { delete(f.files, signatureName) }, nil, "release 1.2.0 has no file SHA256SUMS.sig"},
		"no checksums":                         {func(f *fakeRelease) { delete(f.files, sumsName) }, nil, "release 1.2.0 has no file SHA256SUMS"},
		"changed checksums":                    {func(f *fakeRelease) { f.files[sumsName][0] ^= 1 }, ErrSignature, ""},
		"changed archive":                      {func(f *fakeRelease) { f.files[linuxArchive] = tarGz(t, "jobboard", "evil") }, ErrChecksum, ""},
		"no archive":                           {func(f *fakeRelease) { delete(f.files, linuxArchive) }, nil, "has no file " + linuxArchive},
		"older signed files under a newer tag": {func(f *fakeRelease) { f.tag = "v9.0.0" }, nil, "SHA256SUMS does not name jobboard_9.0.0_linux_arm64.tar.gz"},
		"archive named twice": {func(f *fakeRelease) {
			f.files[sumsName] = slices.Concat(f.files[sumsName], f.files[sumsName])
			f.files[signatureName] = f.sign(f.key, f.files[sumsName])
		}, nil, "no usable checksum"},
		"archive without the program":   {func(f *fakeRelease) { f.publish(linuxArchive, tarGz(t, "bin/jobboard", "new")) }, nil, "it holds no jobboard"},
		"archive with an empty program": {func(f *fakeRelease) { f.publish(linuxArchive, tarGz(t, "jobboard", "")) }, nil, "is empty"},
		"not an archive":                {func(f *fakeRelease) { f.publish(linuxArchive, []byte("text")) }, nil, "open " + linuxArchive},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeRelease(t, "linux")
			f.publish(linuxArchive, tarGz(t, "jobboard", "new"))
			tc.change(f)
			program, err := f.install()
			if program != nil || err == nil || tc.is != nil && !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.text) {
				t.Errorf("program %q, error %v", program, err)
			}
		})
	}
}

func TestTheArchiveIsNotDownloadedBeforeTheSignatureIsChecked(t *testing.T) {
	f := newFakeRelease(t, "linux")
	f.publish(linuxArchive, tarGz(t, "jobboard", "new"))
	f.files[signatureName] = nil
	if _, err := f.install(); !errors.Is(err, ErrSignature) {
		t.Fatal(err)
	}
	for _, r := range f.requests {
		if strings.Contains(r.URL.Path, linuxArchive) {
			t.Error("the archive was downloaded")
		}
	}
}

func TestLatest(t *testing.T) {
	f := newFakeRelease(t, "linux")
	f.status = http.StatusNotFound
	if _, err := f.source.Latest(t.Context()); !errors.Is(err, ErrNoRelease) {
		t.Errorf("not found: %v", err)
	}
	f.status = http.StatusForbidden
	if _, err := f.source.Latest(t.Context()); err == nil || errors.Is(err, ErrNoRelease) || !strings.Contains(err.Error(), "403") {
		t.Errorf("refused: %v", err)
	}
	f.status, f.tag = http.StatusOK, "nightly"
	if _, err := f.source.Latest(t.Context()); err == nil || !strings.Contains(err.Error(), `"nightly"`) {
		t.Errorf("odd tag: %v", err)
	}
}

func TestRequestsCarryNoCredentials(t *testing.T) {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN", "JOBBOARD_TOKEN"} {
		t.Setenv(name, "secret-token")
	}
	f := newFakeRelease(t, "linux")
	f.publish(linuxArchive, tarGz(t, "jobboard", "new"))
	if _, err := f.install(); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 4 {
		t.Errorf("%d requests, want 4", len(f.requests))
	}
	allowed := []string{"Accept", "Accept-Encoding", "User-Agent"}
	for _, r := range f.requests {
		for name, values := range r.Header {
			if !slices.Contains(allowed, name) || strings.Contains(strings.Join(values, " "), "secret") {
				t.Errorf("%s sent %s: %q", r.URL.Path, name, values)
			}
		}
		if r.URL.RawQuery != "" {
			t.Errorf("%s sent the query %q", r.URL.Path, r.URL.RawQuery)
		}
	}
}

func TestDownloadsStayEncrypted(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("an unencrypted request was sent") }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer secure.Close()
	source := NewSource()
	source.BaseURL = secure.URL
	source.HTTP = secure.Client()
	source.HTTP.CheckRedirect = checkRedirect
	if _, err := source.Latest(t.Context()); err == nil || !strings.Contains(err.Error(), "does not use https") {
		t.Errorf("redirect: %v", err)
	}
	if _, err := source.get(t.Context(), plain.URL, "", 1); err == nil || !strings.Contains(err.Error(), "does not use https") {
		t.Errorf("file: %v", err)
	}
}

func TestAnswersAreLimited(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("12345")) }))
	defer s.Close()
	source := &Source{BaseURL: s.URL, HTTP: s.Client()}
	if body, err := source.get(t.Context(), s.URL, "", 5); err != nil || string(body) != "12345" {
		t.Errorf("at the limit: %q, %v", body, err)
	}
	if _, err := source.get(t.Context(), s.URL, "", 4); err == nil {
		t.Error("an answer over the limit was accepted")
	}
}

func TestTheBuiltInKeyIsUsable(t *testing.T) {
	source := NewSource()
	if !bytes.Contains(source.PublicKey, []byte("BEGIN PUBLIC KEY")) {
		t.Error("no public key is built in")
	}
	if _, err := parseKey(source.PublicKey); err != nil {
		t.Error(err)
	}
	if source.BaseURL != "https://api.github.com" {
		t.Errorf("releases come from %s", source.BaseURL)
	}
}

func TestOtherKeysAreRefused(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string][]byte{"P-384": publicPEM(t, key.Public()), "not PEM": []byte("key"), "empty": nil} {
		if _, err := parseKey(text); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestVersions(t *testing.T) {
	for text, want := range map[string]string{
		"v1.2.0": "1.2.0", "1.2.0": "1.2.0", "1.2.0-rc.1": "1.2.0-rc.1",
		"dev": "", "": "", "1.2": "", "v0.0.0-snapshot-0123456789ab": "", "051022a": "",
		"v1.2.0-3-gabc1234": "", "v1.2.0-dirty": "", "v1.2.0-3-gabc1234-dirty": "", "1.2.0/../x": "", "01.2.0": "",
	} {
		if v, ok := ParseVersion(text); ok != (want != "") || ok && v.String() != want {
			t.Errorf("ParseVersion(%q) = %s, %v", text, v, ok)
		}
	}
	for _, tc := range []struct {
		current, latest string
		older           bool
	}{
		{"1.2.0", "1.2.0", false}, {"1.2.0", "1.2.1", true}, {"1.10.0", "1.9.9", false}, {"1.9.9", "1.10.0", true},
		{"2.0.0", "1.9.0", false}, {"1.2.0-rc.1", "1.2.0", true}, {"1.2.0", "1.2.0-rc.1", false}, {"1.3.0-rc.1", "1.2.0", false},
	} {
		current, _ := ParseVersion(tc.current)
		latest, _ := ParseVersion(tc.latest)
		if got := current.OlderThan(latest); got != tc.older {
			t.Errorf("%s older than %s = %v", tc.current, tc.latest, got)
		}
	}
}
