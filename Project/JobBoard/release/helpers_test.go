package release_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	configScript = ".claude/skills/git-workflow/scripts/workflow-config.sh"
	releaseShell = "Project/JobBoard/release.sh"
	publicKey    = "Project/JobBoard/release/jobboard.pub"
	outDir       = "Build/JobBoard/release"
	version      = "1.2.0"
	tag          = "v" + version
	archiveName  = "jobboard_1.2.0_linux_amd64.tar.gz"
	keyMarker    = "stub-private-key-material"
)

var installScripts = []string{"install.ps1", "install.sh"}

var tools = []string{"goreleaser", "syft", "cosign", "cosign-windows-amd64", "gh"}

const goreleaserStub = `#!/usr/bin/env bash
if [ "$1" = --version ]; then echo "GitVersion:    ${STUB_GORELEASER_VERSION:-@VERSION@}"; exit 0; fi
if [ "$1" != release ]; then exit 1; fi
echo "goreleaser $* tag=${GORELEASER_CURRENT_TAG:-}" >>"$STUB_LOG"
mkdir -p Build/JobBoard/release
echo archive >Build/JobBoard/release/jobboard_1.2.0_linux_amd64.tar.gz
printf '0000  %s\n' jobboard_1.2.0_linux_amd64.tar.gz install.ps1 install.sh >Build/JobBoard/release/SHA256SUMS
if [ -n "${STUB_LOSE_ARCHIVE:-}" ]; then rm Build/JobBoard/release/*.tar.gz; fi
exit "${STUB_BUILD_EXIT:-0}"
`

const syftStub = `#!/usr/bin/env bash
if [ "$1" = version ]; then echo "Version:       ${STUB_SYFT_VERSION:-@VERSION@}"; exit 0; fi
echo "syft $*" >>"$STUB_LOG"
`

const cosignStub = `#!/usr/bin/env bash
if [ "$1" = version ]; then echo "GitVersion:    v${STUB_COSIGN_VERSION:-@VERSION@}"; exit 0; fi
echo "cosign $1" >>"$STUB_LOG"
if [ "$1" = sign-blob ]; then
  if [ "${STUB_SIGN_EXIT:-0}" != 0 ]; then exit "$STUB_SIGN_EXIT"; fi
  printf 'c2lnbmF0dXJl' >Build/JobBoard/release/SHA256SUMS.sig
  exit 0
fi
exit "${STUB_VERIFY_EXIT:-0}"
`

const ghStub = `#!/usr/bin/env bash
echo "gh $*" >>"$STUB_LOG"
case "$1 $2" in
  "api "*)
    if [ -n "${STUB_API_FAILS:-}" ]; then echo "HTTP 401" >&2; exit 1; fi
    echo "${STUB_CI_STATE-success}" ;;
  "release view")
    case "${STUB_RELEASE:-}" in
      exists) echo "https://example.invalid/release" ;;
      unreachable) echo "no network" >&2; exit 1 ;;
      *) echo "release not found" >&2; exit 1 ;;
    esac ;;
  "release create") exit "${STUB_UPLOAD_EXIT:-0}" ;;
  *) exit 99 ;;
esac
`

type scratch struct {
	t     *testing.T
	bash  string
	root  string
	stubs string
	log   string
	path  string
	env   map[string]string
}

func newScratch(t *testing.T) *scratch {
	t.Helper()
	bash := findBash(t)
	base := t.TempDir()
	s := &scratch{
		t:     t,
		bash:  bash,
		root:  filepath.Join(base, "repo"),
		stubs: filepath.Join(base, "stubs"),
		log:   filepath.Join(base, "calls.log"),
		path:  pathWithout(tools...),
	}
	key := filepath.Join(base, "keys", "release.key")
	writeFile(t, key, keyMarker)
	s.env = map[string]string{"COSIGN_KEY": key, "STUB_LOG": s.log}

	source := repositoryRoot(t)
	for _, name := range []string{configScript, releaseShell} {
		writeFile(t, filepath.Join(s.root, filepath.FromSlash(name)), readFile(t, filepath.Join(source, filepath.FromSlash(name))))
	}
	writeFile(t, filepath.Join(s.root, ".claude", "workflow.conf"), "REPO=example/scratch\nMAIN_BRANCH=main\n")
	writeFile(t, filepath.Join(s.root, ".gitignore"), "/Build/\n")
	writeFile(t, filepath.Join(s.root, filepath.FromSlash(publicKey)), "stub public key\n")

	for _, name := range installScripts {
		writeFile(t, filepath.Join(s.root, "Project", "JobBoard", "install", name), "stub "+name+"\n")
	}

	s.stub("goreleaser", strings.ReplaceAll(goreleaserStub, "@VERSION@", pinnedVersion(t, "goreleaser")))
	s.stub("syft", strings.ReplaceAll(syftStub, "@VERSION@", pinnedVersion(t, "syft")))
	s.stub("cosign", strings.ReplaceAll(cosignStub, "@VERSION@", pinnedVersion(t, "cosign")))
	s.stub("gh", ghStub)

	origin := filepath.Join(base, "origin.git")
	s.git("init", "--quiet", "--bare", origin)
	s.git("init", "--quiet", "--initial-branch=main")
	s.git("remote", "add", "origin", origin)
	s.commit("start")
	s.git("tag", tag)
	s.git("push", "--quiet", "origin", "main", tag)
	return s
}

func (s *scratch) stub(name, body string) {
	s.t.Helper()
	path := filepath.Join(s.stubs, name)
	writeFile(s.t, path, body)
	if err := os.Chmod(path, 0o700); err != nil {
		s.t.Fatal(err)
	}
}

func (s *scratch) unstub(name string) {
	s.t.Helper()
	if err := os.Remove(filepath.Join(s.stubs, name)); err != nil {
		s.t.Fatal(err)
	}
	for _, dir := range filepath.SplitList(s.path) {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			s.t.Skipf("%s is installed in %s, which the test needs", name, dir)
		}
	}
}

func (s *scratch) environment() []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		return name == "PATH" || strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "GH_") ||
			strings.HasPrefix(name, "GITHUB_") || strings.HasPrefix(name, "COSIGN_") || strings.HasPrefix(name, "STUB_")
	})
	env = append(env,
		"PATH="+s.stubs+string(os.PathListSeparator)+s.path,
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Scratch", "GIT_AUTHOR_EMAIL=scratch@example.invalid",
		"GIT_COMMITTER_NAME=Scratch", "GIT_COMMITTER_EMAIL=scratch@example.invalid",
		"GH_HOST=github.invalid", "GH_TOKEN=none", "GH_CONFIG_DIR="+s.stubs)
	for name, value := range s.env {
		env = append(env, name+"="+value)
	}
	return env
}

func (s *scratch) git(args ...string) {
	s.t.Helper()
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = s.root
	cmd.Env = s.environment()
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (s *scratch) commit(message string) {
	s.t.Helper()
	s.git("add", "--all")
	s.git("commit", "--quiet", "--allow-empty", "--message", message)
}

func (s *scratch) run(args ...string) (string, int) {
	s.t.Helper()
	cmd := exec.Command(s.bash, append([]string{releaseShell}, args...)...)
	cmd.Dir = s.root
	cmd.Env = s.environment()
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		s.t.Fatal(err)
	}
	if strings.Contains(string(out), keyMarker) {
		s.t.Errorf("the output shows the private key:\n%s", out)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (s *scratch) calls() string {
	s.t.Helper()
	data, err := os.ReadFile(s.log)
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	return string(data)
}

func findBash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		path, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash is not installed")
		}
		return path
	}
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git is not installed")
	}
	for dir := filepath.FromSlash(strings.TrimSpace(string(out))); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		path := filepath.Join(dir, "bin", "bash.exe")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	t.Skip("Git Bash is not installed")
	return ""
}

func pathWithout(names ...string) string {
	kept := slices.DeleteFunc(filepath.SplitList(os.Getenv("PATH")), func(dir string) bool {
		return slices.ContainsFunc(names, func(name string) bool {
			for _, suffix := range []string{"", ".exe"} {
				if _, err := os.Stat(filepath.Join(dir, name+suffix)); err == nil {
					return true
				}
			}
			return false
		})
	})
	if runtime.GOOS != "windows" {
		for _, dir := range []string{"/usr/bin", "/bin"} {
			if !slices.Contains(kept, dir) {
				kept = append(kept, dir)
			}
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func realTool(t *testing.T, name, versionArgument string, programs ...string) string {
	t.Helper()
	wanted := pinnedVersion(t, name)
	for _, program := range programs {
		path, err := exec.LookPath(program)
		if err != nil {
			continue
		}
		out, err := exec.Command(path, versionArgument).Output()
		if err == nil && regexp.MustCompile(`(?m)Version:\s+v?`+regexp.QuoteMeta(wanted)+`\s*$`).Match(out) {
			return path
		}
	}
	t.Skipf("%s v%s is not installed", name, wanted)
	return ""
}

func pinnedVersion(t *testing.T, name string) string {
	t.Helper()
	script := readFile(t, filepath.Join(repositoryRoot(t), filepath.FromSlash(releaseShell)))
	found := regexp.MustCompile(`(?m)^` + name + `_version="([^"]+)"$`).FindStringSubmatch(script)
	if found == nil {
		t.Fatalf("release.sh pins no version of %s", name)
	}
	return found[1]
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(fmt.Errorf("write %s: %w", path, err))
	}
}
