package release_test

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
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/release"
)

const (
	snapshotVariable = "JOBBOARD_INSTALL_SNAPSHOT"
	nextStep         = "Run `jobboard init` inside a repository"
)

var pemBlock = regexp.MustCompile(`(?s)-----BEGIN PUBLIC KEY-----.*?-----END PUBLIC KEY-----`)

type servedRelease struct {
	t       *testing.T
	url     string
	version string
	key     *ecdsa.PrivateKey
	files   map[string][]byte
}

func serveRelease(t *testing.T) *servedRelease {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &servedRelease{t: t, version: version, key: key, files: map[string][]byte{}}
	if dir := os.Getenv(snapshotVariable); dir != "" {
		r.addSnapshot(dir)
	} else {
		for _, arch := range []string{"amd64", "arm64"} {
			r.files["jobboard_1.2.0_windows_"+arch+".zip"] = zipOf(t, "jobboard.exe", "new windows "+arch)
			for _, system := range []string{"linux", "darwin"} {
				r.files["jobboard_1.2.0_"+system+"_"+arch+".tar.gz"] = tarOf(t, "jobboard", "new "+system+" "+arch)
			}
		}
		r.sum()
	}
	r.sign(key)
	for _, name := range installScripts {
		r.files[name] = []byte(r.withKey(installScript(t, name)))
	}
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	r.url = server.URL + "/release"
	return r
}

func (r *servedRelease) addSnapshot(dir string) {
	r.t.Helper()
	r.files["SHA256SUMS"] = []byte(readFile(r.t, filepath.Join(dir, "SHA256SUMS")))
	for line := range strings.Lines(string(r.files["SHA256SUMS"])) {
		if _, name, _ := strings.Cut(strings.TrimSpace(line), "  "); strings.HasPrefix(name, "jobboard_") {
			r.files[name] = []byte(readFile(r.t, filepath.Join(dir, name)))
		}
	}
	found := regexp.MustCompile(`jobboard_([^_]+)_linux_amd64`).FindSubmatch(r.files["SHA256SUMS"])
	if found == nil {
		r.t.Fatalf("%s holds no snapshot", dir)
	}
	r.version = string(found[1])
}

func (r *servedRelease) sum() {
	var sums strings.Builder
	for name, body := range r.files {
		if strings.HasPrefix(name, "jobboard_") {
			digest := sha256.Sum256(body)
			sums.WriteString(hex.EncodeToString(digest[:]) + "  " + name + "\n")
		}
	}
	r.files["SHA256SUMS"] = []byte(sums.String())
}

func (r *servedRelease) sign(key *ecdsa.PrivateKey) {
	r.t.Helper()
	digest := sha256.Sum256(r.files["SHA256SUMS"])
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		r.t.Fatal(err)
	}
	r.files["SHA256SUMS.sig"] = []byte(base64.StdEncoding.EncodeToString(signature))
}

func (r *servedRelease) signWithAShortNumber() {
	r.t.Helper()
	for {
		r.sign(r.key)
		der, err := base64.StdEncoding.DecodeString(string(r.files["SHA256SUMS.sig"]))
		if err != nil {
			r.t.Fatal(err)
		}
		if der[3] < 32 {
			return
		}
	}
}

func (r *servedRelease) withKey(script string) string {
	r.t.Helper()
	der, err := x509.MarshalPKIXPublicKey(r.key.Public())
	if err != nil {
		r.t.Fatal(err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	return pemBlock.ReplaceAllLiteralString(script, strings.TrimSpace(string(block)))
}

func (r *servedRelease) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	body, ok := r.files[strings.TrimPrefix(request.URL.Path, "/release/")]
	if !ok {
		http.NotFound(w, request)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(body)
}

func (r *servedRelease) archive(system, arch string) string {
	name := "jobboard_" + r.version + "_" + system + "_" + arch
	if system == "windows" {
		return name + ".zip"
	}
	return name + ".tar.gz"
}

func (r *servedRelease) program(system, arch string) string {
	r.t.Helper()
	body := r.files[r.archive(system, arch)]
	var from io.Reader
	if system == "windows" {
		archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			r.t.Fatal(err)
		}
		if from, err = archive.Open("jobboard.exe"); err != nil {
			r.t.Fatal(err)
		}
	} else {
		unzipped, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			r.t.Fatal(err)
		}
		archive := tar.NewReader(unzipped)
		for from == nil {
			header, err := archive.Next()
			if err != nil {
				r.t.Fatal(err)
			}
			if header.Name == "jobboard" {
				from = archive
			}
		}
	}
	program, err := io.ReadAll(from)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(program)
}

type tampering struct {
	name   string
	change func(r *servedRelease, archive string)
	want   string
}

func tamperings() []tampering {
	const badSignature = "the signature of SHA256SUMS is not valid"
	remove := func(name string) func(*servedRelease, string) {
		return func(r *servedRelease, _ string) { delete(r.files, name) }
	}
	signature := func(text string) func(*servedRelease, string) {
		return func(r *servedRelease, _ string) { r.files["SHA256SUMS.sig"] = []byte(text) }
	}
	resigned := func(change func(r *servedRelease, archive string)) func(*servedRelease, string) {
		return func(r *servedRelease, archive string) {
			change(r, archive)
			r.sign(r.key)
		}
	}
	return []tampering{
		{"signature of another key", func(r *servedRelease, _ string) {
			other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				r.t.Fatal(err)
			}
			r.sign(other)
		}, badSignature},
		{"changed SHA256SUMS", func(r *servedRelease, archive string) {
			r.files[archive] = append(r.files[archive], 0)
			r.sum()
		}, badSignature},
		{"signature that is not base64", signature("<html>"), badSignature},
		{"signature that is not DER", signature(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 70))), badSignature},
		{"signature of zeros", signature(base64.StdEncoding.EncodeToString([]byte{0x30, 6, 2, 1, 0, 2, 1, 0})), badSignature},
		{"empty signature", signature(""), badSignature},
		{"changed archive", func(r *servedRelease, archive string) {
			r.files[archive] = append(r.files[archive], 0)
		}, "ARCHIVE does not match, so the download is damaged or was changed"},
		{"no SHA256SUMS", remove("SHA256SUMS"), "SHA256SUMS cannot be downloaded"},
		{"no signature", remove("SHA256SUMS.sig"), "SHA256SUMS.sig cannot be downloaded"},
		{"no archive", func(r *servedRelease, archive string) { delete(r.files, archive) }, "ARCHIVE cannot be downloaded"},
		{"no archive for this system", resigned(func(r *servedRelease, archive string) {
			delete(r.files, archive)
			r.sum()
		}), "SHA256SUMS does not name one archive for "},
		{"two archives for this system", resigned(func(r *servedRelease, archive string) {
			r.files[strings.Replace(archive, r.version, "9.9.9", 1)] = r.files[archive]
			r.sum()
		}), "SHA256SUMS does not name one archive for "},
		{"archive without the program", resigned(func(r *servedRelease, archive string) {
			r.files[archive] = tarOf(r.t, "readme", "x")
			if strings.HasSuffix(archive, ".zip") {
				r.files[archive] = zipOf(r.t, "readme.txt", "x")
			}
			r.sum()
		}), " cannot be unpacked from "},
	}
}

func TestInstallScriptsHoldTheReleaseKey(t *testing.T) {
	t.Parallel()
	for _, name := range installScripts {
		script := installScript(t, name)
		keys := pemBlock.FindAllString(script, -1)
		if len(keys) != 1 || strings.ReplaceAll(keys[0], "\r\n", "\n") != strings.TrimSpace(strings.ReplaceAll(string(release.PublicKey), "\r\n", "\n")) {
			t.Errorf("%s holds %q, not the key in jobboard.pub", name, keys)
		}
		if strings.ContainsFunc(script, func(r rune) bool { return r > 126 }) {
			t.Errorf("%s has a character that is not ASCII", name)
		}
	}
	if strings.Contains(installScript(t, "install.sh"), "\r") {
		t.Error("install.sh has Windows line endings")
	}
}

func TestInstallShInstalls(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		machine      machine
		system, arch string
	}{
		"Linux x64":           {linuxMachine, "linux", "amd64"},
		"Linux arm64":         {machine{"Linux", "aarch64", "0"}, "linux", "arm64"},
		"macOS x64":           {machine{"Darwin", "x86_64", "0"}, "darwin", "amd64"},
		"macOS arm64":         {machine{"Darwin", "arm64", "1"}, "darwin", "arm64"},
		"macOS under Rosetta": {machine{"Darwin", "x86_64", "1"}, "darwin", "arm64"},
	} {
		eachShell(t, name, func(t *testing.T, shell string) {
			r := serveRelease(t)
			s := newShellInstall(t, shell, r, tc.machine)
			out, code := s.run()
			program := s.home + "/.local/bin/jobboard"
			if code != 0 || !strings.Contains(out, "Installed jobboard "+r.version+" as "+s.posix(program)+"\n") || !strings.HasSuffix(out, nextStep+"\n") {
				t.Fatalf("exit code %d:\n%s", code, out)
			}
			if !strings.Contains(out, `  export PATH="`+s.posix(filepath.Dir(program))+`:$PATH"`) {
				t.Errorf("no hint about the PATH:\n%s", out)
			}
			s.holds(program, r.program(tc.system, tc.arch))
			if got := len(tree(t, s.home)) + len(tree(t, s.temp)); got != 1 {
				t.Errorf("%d files are left, want the program only", got)
			}
			if info, err := os.Stat(program); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm() != 0o755) {
				t.Errorf("the program has the mode %v, %v", info.Mode(), err)
			}
		})
	}
}

func TestInstallShReplacesAnOlderProgram(t *testing.T) {
	t.Parallel()
	eachShell(t, "older", func(t *testing.T, shell string) {
		r := serveRelease(t)
		s := newShellInstall(t, shell, r, linuxMachine)
		root := filepath.Join(s.home, "portable")
		program := filepath.Join(root, "bin", "jobboard")
		writeFile(t, program, "old")
		s.env["JOBBOARD_HOME"] = s.posix(root)
		s.script = "PATH=\"$PATH:$JOBBOARD_HOME/bin\"\n" + s.script
		out, code := s.run()
		if code != 0 || strings.Contains(out, "PATH") {
			t.Errorf("exit code %d:\n%s", code, out)
		}
		s.holds(program, r.program("linux", "amd64"))
	})
}

func TestInstallShDownloadsWithWget(t *testing.T) {
	t.Parallel()
	eachShell(t, "wget", func(t *testing.T, shell string) {
		for _, missing := range []string{"", "SHA256SUMS.sig"} {
			r := serveRelease(t)
			delete(r.files, missing)
			s := newShellInstall(t, shell, r, linuxMachine, "curl")
			if out, code := s.run(); (code == 0) != (missing == "") {
				t.Errorf("exit code %d without %q:\n%s", code, missing, out)
			}
		}
	})
}

func TestInstallShRefusesATamperedRelease(t *testing.T) {
	t.Parallel()
	for _, tt := range tamperings() {
		eachShell(t, tt.name, func(t *testing.T, shell string) {
			r := serveRelease(t)
			archive := r.archive("linux", "amd64")
			tt.change(r, archive)
			s := newShellInstall(t, shell, r, linuxMachine)
			s.refused(strings.ReplaceAll(tt.want, "ARCHIVE", archive))
		})
	}
}

func TestInstallShIsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		machine       machine
		without, want string
		arrange       func(*shellInstall)
	}{
		"Windows":           {machine{"MINGW64_NT-10.0", "x86_64", "0"}, "", "use install.ps1 on Windows", nil},
		"32-bit":            {machine{"Linux", "i686", "0"}, "", "no jobboard for the processor i686", nil},
		"no openssl":        {linuxMachine, "openssl", "sudo apt install openssl", nil},
		"no download tool":  {linuxMachine, "curl wget", "curl or wget is needed", nil},
		"no home":           {linuxMachine, "", "HOME is not set", func(s *shellInstall) { s.script = "unset HOME\n" + s.script }},
		"program is folder": {linuxMachine, "", "is a folder", func(s *shellInstall) { writeFile(s.t, filepath.Join(s.home, ".local/bin/jobboard/x"), "x") }},
	} {
		eachShell(t, name, func(t *testing.T, shell string) {
			s := newShellInstall(t, shell, serveRelease(t), tc.machine, strings.Fields(tc.without)...)
			if tc.arrange != nil {
				tc.arrange(s)
			}
			s.refused(tc.want)
		})
	}
}

func TestInstallShParses(t *testing.T) {
	t.Parallel()
	eachShell(t, "syntax", func(t *testing.T, shell string) {
		cmd := exec.Command(shell, "-n")
		cmd.Stdin = strings.NewReader(installScript(t, "install.sh"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v:\n%s", err, out)
		}
	})
}

type machine struct {
	kernel, processor, hasARM string
}

var linuxMachine = machine{"Linux", "x86_64", "0"}

type shellInstall struct {
	t      *testing.T
	shell  string
	script string
	home   string
	temp   string
	tools  string
	env    map[string]string
}

func eachShell(t *testing.T, name string, test func(t *testing.T, shell string)) {
	t.Helper()
	bash := findBash(t)
	shells := map[string]string{"bash": bash}
	if runtime.GOOS == "windows" {
		shells = map[string]string{"bash": filepath.Join(filepath.Dir(bash), "..", "usr", "bin", "bash.exe"), "dash": filepath.Join(filepath.Dir(bash), "..", "usr", "bin", "dash.exe")}
	} else if dash, err := exec.LookPath("dash"); err == nil {
		shells["dash"] = dash
	}
	for kind, shell := range shells {
		t.Run(name+"/"+kind, func(t *testing.T) {
			t.Parallel()
			if _, err := os.Stat(shell); err != nil {
				t.Skipf("%s is not installed", kind)
			}
			test(t, shell)
		})
	}
}

func newShellInstall(t *testing.T, shell string, r *servedRelease, on machine, without ...string) *shellInstall {
	t.Helper()
	base := t.TempDir()
	s := &shellInstall{t: t, shell: shell, script: string(r.files["install.sh"]), home: filepath.Join(base, "home"), temp: filepath.Join(base, "temp"), tools: filepath.Join(base, "tools")}
	for _, dir := range []string{s.home, s.temp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.env = map[string]string{
		"PATH": s.tools, "HOME": s.posix(s.home), "TMPDIR": s.posix(s.temp), "NO_PROXY": "127.0.0.1",
		"JOBBOARD_DOWNLOAD_URL": r.url, "SYSTEMROOT": os.Getenv("SYSTEMROOT"),
	}
	s.wrapTools(without)
	s.tool("uname", "if [ \"$1\" = -m ]; then echo "+on.processor+"; else echo "+on.kernel+"; fi")
	s.tool("sysctl", "echo "+on.hasARM)
	return s
}

func (s *shellInstall) posix(path string) string {
	if volume := filepath.VolumeName(path); volume != "" {
		return "/" + strings.ToLower(volume[:1]) + filepath.ToSlash(path[len(volume):])
	}
	return path
}

func (s *shellInstall) tool(name, body string) {
	s.t.Helper()
	path := filepath.Join(s.tools, name)
	writeFile(s.t, path, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(path, 0o700); err != nil {
		s.t.Fatal(err)
	}
}

func (s *shellInstall) wrapTools(without []string) {
	s.t.Helper()
	for _, name := range []string{"openssl", "curl", "wget", "tar", "gzip", "mktemp", "mkdir", "rm", "cp", "mv", "chmod", "tr", "sed", "grep"} {
		if slices.Contains(without, name) {
			continue
		}
		path := s.find(name)
		switch {
		case path != "":
			s.tool(name, `exec "`+s.posix(path)+`" "$@"`)
		case name == "wget":
			s.tool(name, `exec "`+s.posix(s.find("curl"))+`" -fsS -o "$3" "$4"`)
		default:
			s.t.Skipf("%s is not installed", name)
		}
	}
}

func (s *shellInstall) find(name string) string {
	if runtime.GOOS == "windows" {
		root := filepath.Dir(filepath.Dir(filepath.Dir(s.shell)))
		for _, dir := range []string{"usr/bin", "ucrt64/bin", "mingw64/bin", "clangarm64/bin"} {
			path := filepath.Join(root, filepath.FromSlash(dir), name+".exe")
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
		return ""
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

func (s *shellInstall) run() (string, int) {
	s.t.Helper()
	if s.env["HOME"] != s.posix(s.home) || s.env["TMPDIR"] != s.posix(s.temp) {
		s.t.Fatal("the script would run outside the folder of the test")
	}
	cmd := exec.Command(s.shell)
	cmd.Dir = s.temp
	cmd.Stdin = strings.NewReader(s.script)
	for name, value := range s.env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		s.t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (s *shellInstall) refused(want string) {
	s.t.Helper()
	before := tree(s.t, s.home)
	out, code := s.run()
	if code != 1 || !strings.Contains(out, "install.sh: nothing was installed: ") || !strings.Contains(out, want) || strings.Contains(out, nextStep) {
		s.t.Errorf("exit code %d, want 1 with %q:\n%s", code, want, out)
	}
	if after := tree(s.t, s.home); !maps.Equal(before, after) || len(tree(s.t, s.temp)) != 0 {
		s.t.Errorf("the refused install left %v, and %v in the temporary folder", after, tree(s.t, s.temp))
	}
}

func (s *shellInstall) holds(path, want string) {
	s.t.Helper()
	if readFile(s.t, path) != want {
		s.t.Errorf("%s is not the program of the release", path)
	}
}

func installScript(t *testing.T, name string) string {
	t.Helper()
	return readFile(t, filepath.Join(repositoryRoot(t), "Project", "JobBoard", "install", name))
}

func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files[path] = readFile(t, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func archiveFiles(name, body string) [][2]string {
	return [][2]string{{licenseFile, "licence"}, {noticesFile, "notices"}, {name, body}}
}

func zipOf(t *testing.T, name, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, entry := range archiveFiles(name, body) {
		file, err := archive.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, entry[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func tarOf(t *testing.T, name, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	archive := tar.NewWriter(zipped)
	for _, entry := range archiveFiles(name, body) {
		if err := archive.WriteHeader(&tar.Header{Name: entry[0], Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(entry[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(archive, entry[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(archive.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
