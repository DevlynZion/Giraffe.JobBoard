package release_test

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const maxArchiveSize = 15_000_000

func TestGoReleaserConfigurationIsValid(t *testing.T) {
	t.Parallel()
	goreleaser := realTool(t, "goreleaser", "--version", "goreleaser")
	cmd := exec.Command(goreleaser, "check")
	cmd.Dir = repositoryRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("goreleaser check: %v\n%s", err, out)
	}
}

func TestSigningWithAThrowawayKeyPair(t *testing.T) {
	t.Parallel()
	cosign := realTool(t, "cosign", "version", "cosign", "cosign-windows-amd64")

	t.Run("matching key", func(t *testing.T) {
		t.Parallel()
		s := newSigningScratch(t, cosign, "")
		out, code := s.run(version)
		if code != 0 {
			t.Fatalf("exit code %d:\n%s", code, out)
		}
		if !strings.Contains(s.calls(), "gh release create") {
			t.Errorf("calls:\n%s", s.calls())
		}
		sums := readFile(t, filepath.Join(s.root, filepath.FromSlash(outDir), "SHA256SUMS"))
		signature := readFile(t, filepath.Join(s.root, filepath.FromSlash(outDir), "SHA256SUMS.sig"))
		key := readFile(t, filepath.Join(s.root, filepath.FromSlash(publicKey)))
		if !signed(t, key, signature, sums) {
			t.Error("SHA256SUMS.sig is not an ECDSA P-256 signature of SHA256SUMS")
		}
		if signed(t, key, signature, sums+"0000  extra.zip\n") {
			t.Error("a changed SHA256SUMS is accepted")
		}
	})

	t.Run("changed SHA256SUMS", func(t *testing.T) {
		t.Parallel()
		s := newSigningScratch(t, cosign, `if [ "$1" = sign-blob ]; then echo "0000  extra.zip" >>Build/JobBoard/release/SHA256SUMS; fi`)
		refusedSignature(t, s)
	})

	t.Run("another public key", func(t *testing.T) {
		t.Parallel()
		s := newSigningScratch(t, cosign, "")
		other := keyPair(t, cosign)
		writeFile(t, filepath.Join(s.root, filepath.FromSlash(publicKey)), readFile(t, other+".pub"))
		s.commit("another key")
		s.git("tag", "--force", tag)
		s.git("push", "--quiet", "--force", "origin", tag)
		refusedSignature(t, s)
	})
}

func newSigningScratch(t *testing.T, cosign, afterCall string) *scratch {
	t.Helper()
	s := newScratch(t)
	key := keyPair(t, cosign)
	writeFile(t, filepath.Join(s.root, filepath.FromSlash(publicKey)), readFile(t, key+".pub"))
	s.commit("public key")
	s.git("tag", "--force", tag)
	s.git("push", "--quiet", "--force", "origin", tag)
	s.env["COSIGN_KEY"] = key + ".key"
	s.env["COSIGN_PASSWORD"] = "throwaway"
	s.env["HTTPS_PROXY"] = "http://127.0.0.1:9"
	s.env["HTTP_PROXY"] = "http://127.0.0.1:9"
	s.env["STUB_REAL_COSIGN"] = cosign
	s.stub("cosign", "#!/usr/bin/env bash\n\"$STUB_REAL_COSIGN\" \"$@\" || exit $?\n"+afterCall+"\n")
	return s
}

func keyPair(t *testing.T, cosign string) string {
	t.Helper()
	prefix := filepath.Join(t.TempDir(), "throwaway")
	cmd := exec.Command(cosign, "generate-key-pair", "--output-key-prefix", prefix)
	cmd.Env = append(os.Environ(), "COSIGN_PASSWORD=throwaway")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cosign generate-key-pair: %v\n%s", err, out)
	}
	return prefix
}

func refusedSignature(t *testing.T, s *scratch) {
	t.Helper()
	out, code := s.run(version)
	if code != 1 || !strings.Contains(out, "the signature does not match") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	if strings.Contains(s.calls(), "gh release create") {
		t.Errorf("a wrong signature was uploaded:\n%s", s.calls())
	}
}

func signed(t *testing.T, publicPEM, signature, content string) bool {
	t.Helper()
	block, _ := pem.Decode([]byte(publicPEM))
	if block == nil {
		t.Fatal("the public key is not PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		t.Fatalf("the public key is a %T, not ECDSA P-256", parsed)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(content))
	return ecdsa.VerifyASN1(key, digest[:], raw)
}

func TestSnapshotsAreCompleteAndReproducible(t *testing.T) {
	if os.Getenv("JOBBOARD_RELEASE_BUILD_TEST") == "" {
		t.Skip("set JOBBOARD_RELEASE_BUILD_TEST=1 to build two snapshots of HEAD")
	}
	realTool(t, "goreleaser", "--version", "goreleaser")
	realTool(t, "syft", "version", "syft")
	first := buildSnapshot(t, filepath.Join(t.TempDir(), "first"))
	second := buildSnapshot(t, filepath.Join(t.TempDir(), "in", "another", "folder"))

	for _, target := range []string{"windows_amd64.zip", "windows_arm64.zip", "darwin_amd64.tar.gz", "darwin_arm64.tar.gz", "linux_amd64.tar.gz", "linux_arm64.tar.gz"} {
		sum := first.sum(t, target)
		if again := second.sum(t, target); again != sum {
			t.Errorf("%s: %v in one folder and %v in the other", target, sum, again)
		}
	}
	for _, snapshot := range []snapshot{first, second} {
		if len(snapshot.sums) != 9 {
			t.Errorf("SHA256SUMS has %d files, want six archives, the SBOM and two install scripts: %v", len(snapshot.sums), snapshot.sums)
		}
		for name, sum := range snapshot.sums {
			snapshot.check(t, name, sum)
		}
	}
}

type snapshot struct {
	root      string
	dir       string
	committed int64
	sums      map[string]string
}

func buildSnapshot(t *testing.T, root string) snapshot {
	t.Helper()
	bash := findBash(t)
	clone := exec.Command("git", "clone", "--quiet", "--no-hardlinks", repositoryRoot(t), root)
	if out, err := clone.CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v\n%s", err, out)
	}
	cmd := exec.Command(bash, releaseShell, "--snapshot")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("release.sh --snapshot: %v\n%s", err, out)
	}
	commitTime, err := exec.Command("git", "-C", root, "show", "--no-patch", "--format=%ct", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	committed, err := strconv.ParseInt(strings.TrimSpace(string(commitTime)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot{root: root, dir: filepath.Join(root, filepath.FromSlash(outDir)), committed: committed, sums: map[string]string{}}
	for line := range strings.Lines(readFile(t, filepath.Join(s.dir, "SHA256SUMS"))) {
		sum, name, found := strings.Cut(strings.TrimSpace(line), "  ")
		if !found {
			t.Fatalf("SHA256SUMS has the line %q", line)
		}
		s.sums[name] = sum
	}
	if _, err := os.Stat(filepath.Join(s.dir, "SHA256SUMS.sig")); err == nil {
		t.Error("a snapshot has a signature")
	}
	return s
}

func (s snapshot) sum(t *testing.T, target string) [2]string {
	t.Helper()
	for name, sum := range s.sums {
		if strings.HasPrefix(name, "jobboard_") && strings.HasSuffix(name, "_"+target) {
			return [2]string{name, sum}
		}
	}
	t.Errorf("SHA256SUMS has no archive for %s", target)
	return [2]string{}
}

func (s snapshot) check(t *testing.T, name, sum string) {
	t.Helper()
	path := filepath.Join(s.dir, name)
	content := readFile(t, path)
	digest := sha256.Sum256([]byte(content))
	if got := hex.EncodeToString(digest[:]); got != sum {
		t.Errorf("%s has the checksum %s, SHA256SUMS says %s", name, got, sum)
	}
	switch {
	case strings.HasSuffix(name, ".cdx.json"):
		var sbom struct {
			BOMFormat  string `json:"bomFormat"`
			Components []struct {
				Name string `json:"name"`
			} `json:"components"`
		}
		if err := json.Unmarshal([]byte(content), &sbom); err != nil {
			t.Fatal(err)
		}
		hasSQLite := slices.ContainsFunc(sbom.Components, func(c struct {
			Name string `json:"name"`
		}) bool {
			return c.Name == "modernc.org/sqlite"
		})
		if sbom.BOMFormat != "CycloneDX" || !hasSQLite {
			t.Errorf("%s is a %q document with %d components", name, sbom.BOMFormat, len(sbom.Components))
		}
	case slices.Contains(installScripts, name):
		if withoutCR := strings.NewReplacer("\r", ""); withoutCR.Replace(content) != withoutCR.Replace(installScript(t, name)) {
			t.Errorf("%s is not the committed file", name)
		}
	case len(content) >= maxArchiveSize:
		t.Errorf("%s has %d bytes, want less than %d", name, len(content), maxArchiveSize)
	case strings.HasSuffix(name, ".zip"):
		s.checkEntries(t, name, "jobboard.exe", zipEntries(t, path))
	default:
		s.checkEntries(t, name, "jobboard", tarEntries(t, path))
	}
}

type archiveEntry struct {
	mode     fs.FileMode
	owner    string
	modified int64
	body     string
}

func (s snapshot) checkEntries(t *testing.T, name, program string, entries map[string]archiveEntry) {
	t.Helper()
	if got := slices.Sorted(maps.Keys(entries)); !slices.Equal(got, []string{licenseFile, noticesFile, program}) {
		t.Errorf("%s holds %v", name, got)
	}
	for file, entry := range entries {
		mode := fs.FileMode(0o644)
		if file == program {
			mode = 0o755
		} else if entry.body != readFile(t, filepath.Join(s.root, file)) {
			t.Errorf("%s in %s is not the committed file", file, name)
		}
		if entry.mode != mode || entry.modified != s.committed || strings.HasSuffix(name, ".tar.gz") && entry.owner != "root:root" {
			t.Errorf("%s in %s has the mode %v, owner %q and time %d, want %v, root:root and %d", file, name, entry.mode, entry.owner, entry.modified, mode, s.committed)
		}
	}
}

func zipEntries(t *testing.T, path string) map[string]archiveEntry {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = archive.Close() }()
	entries := map[string]archiveEntry{}
	for _, file := range archive.File {
		body, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		entries[file.Name] = archiveEntry{mode: file.Mode(), modified: file.Modified.Unix(), body: readAll(t, body)}
		if err := body.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if len(entries) != len(archive.File) {
		t.Errorf("%s holds a file twice", path)
	}
	return entries
}

func tarEntries(t *testing.T, path string) map[string]archiveEntry {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]archiveEntry{}
	for archive := tar.NewReader(unzipped); ; {
		header, err := archive.Next()
		if err == io.EOF {
			return entries
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, twice := entries[header.Name]; twice {
			t.Errorf("%s holds %s twice", path, header.Name)
		}
		entries[header.Name] = archiveEntry{header.FileInfo().Mode(), header.Uname + ":" + header.Gname, header.ModTime.Unix(), readAll(t, archive)}
	}
}

func readAll(t *testing.T, from io.Reader) string {
	t.Helper()
	body, err := io.ReadAll(from)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
