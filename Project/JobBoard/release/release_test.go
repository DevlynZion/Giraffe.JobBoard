package release_test

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseUploadsASignedDraft(t *testing.T) {
	t.Parallel()
	s := newScratch(t)
	out, code := s.run(version)
	if code != 0 {
		t.Fatalf("exit code %d:\n%s", code, out)
	}
	calls := strings.Split(strings.TrimSpace(s.calls()), "\n")
	want := []string{
		"gh api repos/example/scratch/commits/",
		"gh release view v1.2.0 --repo example/scratch",
		"goreleaser release --clean --skip=publish,announce tag=v1.2.0",
		"cosign sign-blob",
		"cosign verify-blob",
		"gh release create v1.2.0 --repo example/scratch --draft --verify-tag --title v1.2.0 --generate-notes " +
			outDir + "/" + archiveName + " " + outDir + "/install.ps1 " + outDir + "/install.sh " + outDir + "/SHA256SUMS " + outDir + "/SHA256SUMS.sig",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls:\n%s", s.calls())
	}
	for i := range want {
		if !strings.HasPrefix(calls[i], want[i]) {
			t.Errorf("call %d is %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestReleaseOfAnAnnotatedPrereleaseTag(t *testing.T) {
	t.Parallel()
	s := newScratch(t)
	s.git("tag", "--annotate", "--message", "candidate", "v2.0.0-rc.1")
	s.git("push", "--quiet", "origin", "v2.0.0-rc.1")
	out, code := s.run("2.0.0-rc.1")
	if code != 0 {
		t.Fatalf("exit code %d:\n%s", code, out)
	}
	if !strings.Contains(s.calls(), "gh release create v2.0.0-rc.1 --repo example/scratch --draft --verify-tag --title v2.0.0-rc.1 --generate-notes --prerelease ") {
		t.Errorf("calls:\n%s", s.calls())
	}
}

func TestReleaseIsRefusedBeforeBuilding(t *testing.T) {
	t.Parallel()
	setenv := func(name, value string) func(*scratch) {
		return func(s *scratch) { s.env[name] = value }
	}
	unstub := func(name string) func(*scratch) {
		return func(s *scratch) { s.unstub(name) }
	}
	tests := []struct {
		name    string
		arrange func(*scratch)
		want    string
	}{
		{"changed file", func(s *scratch) {
			writeFile(s.t, filepath.Join(s.root, ".gitignore"), "/Build/\n/other/\n")
		}, "uncommitted changes"},
		{"untracked file", func(s *scratch) {
			writeFile(s.t, filepath.Join(s.root, "new.txt"), "new")
		}, "uncommitted changes"},
		{"no tag", func(s *scratch) { s.git("tag", "--delete", tag) }, "there is no tag v1.2.0"},
		{"HEAD after the tag", func(s *scratch) { s.commit("later") }, "is not the tag v1.2.0"},
		{"tag not on origin", func(s *scratch) {
			s.git("push", "--quiet", "--delete", "origin", tag)
		}, "git push origin v1.2.0"},
		{"another commit tagged on origin", func(s *scratch) {
			s.commit("later")
			s.git("tag", "--force", tag)
		}, "the tag v1.2.0 on origin is"},
		{"origin unreachable", func(s *scratch) {
			s.git("remote", "set-url", "origin", filepath.Join(s.root, "missing.git"))
		}, "could not read the tags of origin"},
		{"no ci/local status", setenv("STUB_CI_STATE", ""), "has no ci/local success (it is missing)"},
		{"failed ci/local status", setenv("STUB_CI_STATE", "failure"), "has no ci/local success (it is failure)"},
		{"unreadable ci/local status", setenv("STUB_API_FAILS", "1"), "could not read the ci/local status"},
		{"release exists", setenv("STUB_RELEASE", "exists"), "there already is a release or draft for v1.2.0"},
		{"release check fails", setenv("STUB_RELEASE", "unreachable"), "could not check whether v1.2.0 already has a release"},
		{"no repository setting", func(s *scratch) {
			writeFile(s.t, filepath.Join(s.root, ".claude", "workflow.conf"), "MAIN_BRANCH=main\n")
			s.commit("no repo")
			s.git("tag", "--force", tag)
			s.git("push", "--quiet", "--force", "origin", tag)
		}, "REPO is not set"},
		{"no public key", func(s *scratch) {
			s.git("rm", "--quiet", publicKey)
			s.commit("no key")
			s.git("tag", "--force", tag)
			s.git("push", "--quiet", "--force", "origin", tag)
		}, "the public key Project/JobBoard/release/jobboard.pub is not committed"},
		{"no private key", func(s *scratch) { delete(s.env, "COSIGN_KEY") }, "COSIGN_KEY is not set"},
		{"missing private key file", func(s *scratch) {
			s.env["COSIGN_KEY"] = filepath.Join(s.root, "..", "missing.key")
		}, "COSIGN_KEY does not name a readable file"},
		{"private key inside the repository", func(s *scratch) {
			key := filepath.Join(s.root, "Build", "release.key")
			writeFile(s.t, key, keyMarker)
			s.env["COSIGN_KEY"] = key
		}, "the private key is inside this repository"},
		{"no goreleaser", unstub("goreleaser"), "go install github.com/goreleaser/goreleaser/v2@v"},
		{"no syft", unstub("syft"), "go install github.com/anchore/syft/cmd/syft@v"},
		{"no cosign", unstub("cosign"), "go install github.com/sigstore/cosign/v3/cmd/cosign@v"},
		{"no gh", unstub("gh"), "the GitHub CLI (gh) is not installed"},
		{"other goreleaser", setenv("STUB_GORELEASER_VERSION", "2.0.0"), "goreleaser is 2.0.0, but v"},
		{"other syft", setenv("STUB_SYFT_VERSION", "1.0.0-rc.1"), "syft is 1.0.0-rc.1, but v"},
		{"other cosign", setenv("STUB_COSIGN_VERSION", "2.0.0"), "cosign is 2.0.0, but v"},
		{"unknown syft", setenv("STUB_SYFT_VERSION", "[not provided]"), "syft is an unknown version, but v"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			tt.arrange(s)
			out, code := s.run(version)
			if code != 1 || !strings.Contains(out, tt.want) {
				t.Errorf("exit code %d, want 1 with %q:\n%s", code, tt.want, out)
			}
			for _, call := range []string{"goreleaser release", "cosign sign-blob", "gh release create"} {
				if strings.Contains(s.calls(), call) {
					t.Errorf("a refused release called %s:\n%s", call, s.calls())
				}
			}
		})
	}
}

func TestReleaseStopsBeforeTheUpload(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, variable, value, want string
	}{
		{"build fails", "STUB_BUILD_EXIT", "3", ""},
		{"signing fails", "STUB_SIGN_EXIT", "1", "signing SHA256SUMS failed"},
		{"signature does not match", "STUB_VERIFY_EXIT", "1", "the signature does not match Project/JobBoard/release/jobboard.pub"},
		{"archive missing", "STUB_LOSE_ARCHIVE", "1", "SHA256SUMS names " + archiveName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			s.env[tt.variable] = tt.value
			out, code := s.run(version)
			if code == 0 || !strings.Contains(out, tt.want) {
				t.Errorf("exit code %d, want a failure with %q:\n%s", code, tt.want, out)
			}
			if strings.Contains(s.calls(), "gh release create") {
				t.Errorf("a failed release was uploaded:\n%s", s.calls())
			}
		})
	}
}

func TestReleaseReportsAFailedUpload(t *testing.T) {
	t.Parallel()
	s := newScratch(t)
	s.env["STUB_UPLOAD_EXIT"] = "1"
	out, code := s.run(version)
	if code != 1 || !strings.Contains(out, "the upload failed") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
}

func TestReleaseArguments(t *testing.T) {
	t.Parallel()
	s := newScratch(t)
	for _, args := range [][]string{
		{}, {""}, {"v1.2.0"}, {"1.2"}, {"01.2.0"}, {"1.2.0+build"}, {"1.2.0-"}, {"1.2.0 "}, {"--publish"}, {"--snapshot", "1.2.0"},
	} {
		if out, code := s.run(args...); code != 2 {
			t.Errorf("%q: exit code %d, want 2:\n%s", args, code, out)
		}
	}
	if s.calls() != "" {
		t.Errorf("calls:\n%s", s.calls())
	}
}

func TestSnapshotNeedsNoTagKeyCosignOrGitHub(t *testing.T) {
	t.Parallel()
	s := newScratch(t)
	s.git("tag", "--delete", tag)
	s.git("rm", "--quiet", publicKey)
	delete(s.env, "COSIGN_KEY")
	s.unstub("cosign")
	s.unstub("gh")
	out, code := s.run("--snapshot")
	if code != 0 {
		t.Fatalf("exit code %d:\n%s", code, out)
	}
	if got := strings.TrimSpace(s.calls()); got != "goreleaser release --snapshot --clean tag=" {
		t.Errorf("calls:\n%s", got)
	}
}

func TestSnapshotIsRefusedWithoutItsTools(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"goreleaser", "syft"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			s.unstub(name)
			out, code := s.run("--snapshot")
			if code != 1 || !strings.Contains(out, name+" is not installed. Install v"+pinnedVersion(t, name)) {
				t.Errorf("exit code %d:\n%s", code, out)
			}
		})
	}
}

func TestReleaseFindsCosignUnderItsWingetName(t *testing.T) {
	t.Parallel()
	s := newScratch(t)
	s.stub("cosign-windows-amd64", strings.ReplaceAll(cosignStub, "@VERSION@", pinnedVersion(t, "cosign")))
	s.unstub("cosign")
	if out, code := s.run(version); code != 0 {
		t.Fatalf("exit code %d:\n%s", code, out)
	}
}

func TestReleaseReadsTheModuleVersionOfAToolBuiltWithGoInstall(t *testing.T) {
	t.Parallel()
	pinned := pinnedVersion(t, "syft")
	for module, want := range map[string]int{pinned: 0, "1.0.0": 1} {
		t.Run(module, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			s.env["STUB_SYFT_VERSION"] = "[not provided]"
			s.stub("go", "#!/usr/bin/env bash\nprintf '\\tmod\\tgithub.com/anchore/syft\\tv"+module+"\\th1:sum=\\n'\n")
			if out, code := s.run("--snapshot"); code != want {
				t.Errorf("exit code %d, want %d:\n%s", code, want, out)
			}
		})
	}
}
