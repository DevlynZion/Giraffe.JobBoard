package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeRelease struct {
	t        *testing.T
	source   *Source
	tag      string
	files    map[string][]byte
	status   int
	requests []*http.Request
	key      *ecdsa.PrivateKey
}

func newKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key, publicPEM(t, key.Public())
}

func publicPEM(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func newFakeRelease(t *testing.T, goos string) *fakeRelease {
	t.Helper()
	f := &fakeRelease{t: t, tag: "v1.2.0", files: map[string][]byte{}, status: http.StatusOK}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	f.source = NewSource()
	f.source.BaseURL, f.source.OS, f.source.Arch = server.URL, goos, "arm64"
	f.key, f.source.PublicKey = newKey(t)
	return f
}

func (f *fakeRelease) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests = append(f.requests, r)
	if r.URL.Path != latestPath {
		body, ok := f.files[r.URL.Path[1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
		return
	}
	type asset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}
	assets := []asset{}
	for name := range f.files {
		assets = append(assets, asset{name, f.source.BaseURL + "/" + name})
	}
	w.WriteHeader(f.status)
	_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "assets": assets})
}

func (f *fakeRelease) publish(name string, archive []byte) {
	f.files[name] = archive
	sum := sha256.Sum256(archive)
	f.files[sumsName] = []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n" + hex.EncodeToString(make([]byte, 32)) + "  other.txt\n")
	f.files[signatureName] = f.sign(f.key, f.files[sumsName])
}

func (f *fakeRelease) sign(key *ecdsa.PrivateKey, body []byte) []byte {
	f.t.Helper()
	digest := sha256.Sum256(body)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		f.t.Fatal(err)
	}
	return []byte(base64.StdEncoding.EncodeToString(signature))
}

func (f *fakeRelease) install() ([]byte, error) {
	latest, err := f.source.Latest(f.t.Context())
	if err != nil {
		return nil, err
	}
	return f.source.Download(f.t.Context(), latest)
}

func archiveFiles(name, body string) [][2]string {
	return [][2]string{{"LICENSE", "licence"}, {"THIRD-PARTY-NOTICES.txt", "notices"}, {name, body}}
}

func tarGz(t *testing.T, name, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	packed := gzip.NewWriter(&out)
	files := tar.NewWriter(packed)
	for _, entry := range archiveFiles(name, body) {
		if err := files.WriteHeader(&tar.Header{Name: entry[0], Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(entry[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := files.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	if err := packed.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func zipped(t *testing.T, name, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	files := zip.NewWriter(&out)
	for _, entry := range archiveFiles(name, body) {
		file, err := files.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
