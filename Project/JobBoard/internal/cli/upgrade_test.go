package cli

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/update"
)

const (
	fakeSums      = "/SHA256SUMS"
	fakeSignature = "/SHA256SUMS.sig"
	fakeArchive   = "/jobboard_1.2.0_windows_amd64.zip"
	newerRelease  = "notice: jobboard 1.2.0 is available, and this is 1.0.0; install it with: jobboard upgrade\n"
)

type fakeReleases struct {
	c      *testCLI
	files  map[string][]byte
	status int
	asked  int
}

func (f *fakeReleases) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if body, ok := f.files[r.URL.Path]; ok {
		_, _ = w.Write(body)
		return
	}
	f.asked++
	w.WriteHeader(f.status)
	var assets []string
	for path := range f.files {
		assets = append(assets, fmt.Sprintf(`{"name":%q,"browser_download_url":%q}`, path[1:], f.c.releases.BaseURL+path))
	}
	_, _ = fmt.Fprintf(w, `{"tag_name":"v1.2.0","assets":[%s]}`, strings.Join(assets, ","))
}

func newUpgradeCLI(t *testing.T) (*testCLI, *fakeReleases) {
	t.Helper()
	c := newTestCLI(t)
	c.exe = filepath.Join(t.TempDir(), "jobboard.exe")
	if err := os.WriteFile(c.exe, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(c.exe)
	if err != nil {
		t.Fatal(err)
	}
	c.exe = resolved
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	files := zip.NewWriter(&archive)
	for _, entry := range [][2]string{{"LICENSE", "licence"}, {"THIRD-PARTY-NOTICES.txt", "notices"}, {"jobboard.exe", "new"}} {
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
	sums := fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(archive.Bytes()), fakeArchive[1:])
	digest := sha256.Sum256(sums)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeReleases{c: c, status: http.StatusOK, files: map[string][]byte{
		fakeArchive: archive.Bytes(), fakeSums: sums, fakeSignature: []byte(base64.StdEncoding.EncodeToString(signature)),
	}}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	c.releases = update.NewSource()
	c.releases.BaseURL, c.releases.OS, c.releases.Arch = server.URL, "windows", "amd64"
	c.releases.PublicKey = pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})
	return c, f
}

func (c *testCLI) wantProgram(want string) {
	c.t.Helper()
	if body, err := os.ReadFile(c.exe); err != nil || string(body) != want {
		c.t.Errorf("the program holds %q, %v; want %q", body, err, want)
	}
	if entries, err := os.ReadDir(filepath.Dir(c.exe)); err != nil || len(entries) != 1 {
		c.t.Errorf("files beside the program: %v, %v", entries, err)
	}
}

func TestUpgradeInstallsTheLatestRelease(t *testing.T) {
	c, _ := newUpgradeCLI(t)
	c.want([]string{"upgrade"}, 0, "Upgraded jobboard from 1.0.0 to 1.2.0\n", "notice: downloading jobboard 1.2.0\n")
	c.wantProgram("new")
}

func TestUpgradeInJSON(t *testing.T) {
	c, _ := newUpgradeCLI(t)
	code, stdout, stderr := c.run("upgrade", "--json", "--quiet")
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, `{"contract":"1","ok":true,"data":{"version":"1.2.0","previous_version":"1.0.0","upgraded":true,"program":`) {
		t.Errorf("%d, %q, %q", code, stdout, stderr)
	}
}

func TestUpgradeFollowsALinkToTheProgram(t *testing.T) {
	c, _ := newUpgradeCLI(t)
	program, link := c.exe, filepath.Join(t.TempDir(), "jobboard")
	if err := os.Symlink(program, link); err != nil {
		t.Skip("links cannot be made here: ", err)
	}
	c.exe = link
	if code, _, stderr := c.run("upgrade"); code != 0 {
		t.Fatal(stderr)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v", err)
	}
	c.exe = program
	c.wantProgram("new")
}

func TestUpgradeChangesNothingWhenACheckFails(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(f *fakeReleases)
		reason string
	}{
		"wrong signature":   {func(f *fakeReleases) { f.files[fakeSignature] = []byte("AAAA") }, update.ErrSignature.Error()},
		"changed checksums": {func(f *fakeReleases) { f.files[fakeSums] = append(f.files[fakeSums], '\n') }, update.ErrSignature.Error()},
		"changed archive":   {func(f *fakeReleases) { f.files[fakeArchive] = append(f.files[fakeArchive], 0) }, fakeArchive[1:] + ": " + update.ErrChecksum.Error()},
		"missing signature": {func(f *fakeReleases) { delete(f.files, fakeSignature) }, "release 1.2.0 has no file SHA256SUMS.sig"},
	} {
		t.Run(name, func(t *testing.T) {
			c, f := newUpgradeCLI(t)
			tc.change(f)
			c.want([]string{"upgrade", "--quiet"}, 1, "", "error: nothing changed: "+tc.reason+"\n")
			c.wantProgram("old")
		})
	}
}

func TestUpgradeWithoutANewerRelease(t *testing.T) {
	c, f := newUpgradeCLI(t)
	f.status = http.StatusNotFound
	c.want([]string{"upgrade"}, 2, "", "error: nothing changed: no published release was found\n")
	f.status = http.StatusOK
	for version, want := range map[string]string{
		"1.2.0": "jobboard 1.2.0 is up to date; the latest release is 1.2.0\n",
		"1.3.0": "jobboard 1.3.0 is up to date; the latest release is 1.2.0\n",
	} {
		a, run := c.app("upgrade")
		a.info.Version = version
		if code, stdout, stderr := run(); code != 0 || stdout != want || stderr != "" {
			t.Errorf("%s: %d, %q, %q", version, code, stdout, stderr)
		}
	}
	a, run := c.app("upgrade")
	a.info.Version = "dev"
	if code, stdout, stderr := run(); code != 5 || stdout != "" || !strings.Contains(stderr, "development build (dev)") {
		t.Errorf("dev: %d, %q, %q", code, stdout, stderr)
	}
	c.wantProgram("old")
}

func TestUpgradeHasNoOptionThatSkipsTheChecks(t *testing.T) {
	c, _ := newUpgradeCLI(t)
	a := c.parsed()
	for _, name := range []string{"force", "insecure", "skip-verify", "no-verify", "yes"} {
		if newUpgradeCommand(a).Flags().Lookup(name) != nil {
			t.Errorf("upgrade has --%s", name)
		}
	}
	if newUpgradeCommand(a).Flags().HasFlags() {
		t.Error("upgrade has options of its own")
	}
}

func TestUpdateCheckAtMostOnceADay(t *testing.T) {
	c, f := newUpgradeCLI(t)
	run := func(when, stderr string, asked int, args ...string) {
		t.Helper()
		_, _, got := c.run(append([]string{"version"}, args...)...)
		if got != stderr || f.asked != asked {
			t.Errorf("%s: stderr %q after %d requests; want %q after %d", when, got, f.asked, stderr, asked)
		}
	}
	run("quiet", "", 0, "--quiet")
	run("first", newerRelease, 1)
	run("again", "", 1)
	c.now = c.now.Add(24*time.Hour - time.Second)
	run("almost a day later", "", 1)
	c.now = c.now.Add(time.Second)
	run("a day later", newerRelease, 2, "--json")
	c.now = c.now.Add(24 * time.Hour)
	f.status = http.StatusNotFound
	run("not found", "", 3)
	run("not found again", "", 3)
	c.now = c.now.Add(24 * time.Hour)
	c.releases.BaseURL = "http://127.0.0.1:1"
	run("offline", "", 3)
	c.wantProgram("old")
}

func TestUpdateCheckCanBeTurnedOff(t *testing.T) {
	c, f := newUpgradeCLI(t)
	config := filepath.Join(c.home, clientConfigFile)
	set := func(body string) {
		t.Helper()
		if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"update_check": false}`)
	if _, _, stderr := c.run("version"); stderr != "" || f.asked != 0 {
		t.Errorf("off: %q after %d requests", stderr, f.asked)
	}
	set(`{"update_check": no}`)
	if _, _, stderr := c.run("version"); !strings.HasPrefix(stderr, "notice: jobboard does not look for new releases") || f.asked != 0 {
		t.Errorf("broken: %q after %d requests", stderr, f.asked)
	}
	if _, _, stderr := c.run("version"); stderr != "" {
		t.Errorf("broken, again: %q", stderr)
	}
	c.now = c.now.Add(24 * time.Hour)
	set(`{"update_check": true}`)
	if _, _, stderr := c.run("version"); stderr != newerRelease {
		t.Errorf("on: %q", stderr)
	}
}

func TestWhatDoesNotCheckForUpdates(t *testing.T) {
	c, f := newUpgradeCLI(t)
	for _, args := range [][]string{
		{"upgrade", "--help"}, {"server", "--help"}, {"completion", "bash"}, {"__complete", "ver"}, {"version", "--nope"},
	} {
		if _, _, stderr := c.run(args...); strings.Contains(stderr, "is available") || f.asked != 0 {
			t.Errorf("%q: %q after %d requests", args, stderr, f.asked)
		}
	}
	a, run := c.app("version")
	a.info.Version = "v1.0.0-3-gabc1234"
	if _, _, stderr := run(); stderr != "" || f.asked != 0 {
		t.Errorf("development build: %q after %d requests", stderr, f.asked)
	}
}
