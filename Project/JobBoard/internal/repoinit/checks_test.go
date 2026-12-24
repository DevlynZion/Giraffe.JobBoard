package repoinit

import (
	"os"
	"slices"
	"testing"
)

func TestCheckIntegration(t *testing.T) {
	r := newTestRepo(t)
	templates := testTemplates()
	want := func(version string, state IntegrationState, paths ...string) Integration {
		t.Helper()
		before := r.files()
		got, err := CheckIntegration(r.dir, templates, version)
		if err != nil || got.State != state || !slices.Equal(got.Paths, paths) {
			t.Errorf("integration = %s %q, %v; want %s %q", got.State, got.Paths, err, state, paths)
		}
		if after := r.files(); len(after) != len(before) {
			t.Error("the check changed the repository")
		}
		return got
	}
	want(testVersion, IntegrationAbsent)
	r.install(templates, testConfig("claude"))
	if got := want(testVersion, IntegrationCurrent); !got.Upgrade.Empty() || got.Version != testVersion {
		t.Errorf("up to date = %+v", got)
	}
	want("0.9.0", IntegrationNewer)
	r.apply(want("1.1.0", IntegrationOutdated).Upgrade)
	if got := want("1.1.0", IntegrationCurrent); got.Version != "1.1.0" {
		t.Errorf("version = %q", got.Version)
	}
	want("dev", IntegrationOutdated)

	r.write(".jobboard/start.sh", r.read(".jobboard/start.sh")+"echo mine\n")
	want("1.1.0", IntegrationChanged, ".jobboard/start.sh")
	r.write("CLAUDE.md", "# Mine\n")
	if err := os.Remove(r.path(".jobboard/start.cmd")); err != nil {
		t.Fatal(err)
	}
	broken := want("1.1.0", IntegrationMissing, ".jobboard/start.cmd", "CLAUDE.md")
	r.apply(broken.Upgrade, ".jobboard/start.sh")
	want("1.1.0", IntegrationCurrent)
}

func TestCheckIntegrationFailures(t *testing.T) {
	r := newTestRepo(t)
	r.install(testTemplates(), testConfig("claude"))
	if _, err := CheckIntegration(r.dir, testTemplates()[:3], testVersion); err == nil {
		t.Error("an unknown agent product passes")
	}
	r.write(ConfigPath, "{")
	if _, err := CheckIntegration(r.dir, testTemplates(), testVersion); err == nil {
		t.Error("a broken configuration passes")
	}
	if _, err := CheckIntegration(t.TempDir(), testTemplates(), testVersion); err == nil {
		t.Error("a folder outside a repository passes")
	}
}
