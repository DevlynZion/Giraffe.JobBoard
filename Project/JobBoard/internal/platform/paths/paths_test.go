package paths

import (
	"errors"
	"path/filepath"
	"testing"
)

type location struct {
	name    string
	resolve func() (string, error)
}

var locations = []location{
	{"ConfigDir", ConfigDir},
	{"SoloInstancesDir", SoloInstancesDir},
	{"ProgramPath", ProgramPath},
	{"TeamDataDir", TeamDataDir},
}

func assertPaths(t *testing.T, want map[string]string) {
	t.Helper()
	for _, loc := range locations {
		got, err := loc.resolve()
		if err != nil {
			t.Errorf("%s() error = %v", loc.name, err)
			continue
		}
		if got != want[loc.name] {
			t.Errorf("%s() = %q, want %q", loc.name, got, want[loc.name])
		}
	}
}

func assertNotFound(t *testing.T, name string, resolve func() (string, error)) {
	t.Helper()
	got, err := resolve()
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("%s() = %q, %v; want ErrNotFound", name, got, err)
	}
	if got != "" {
		t.Errorf("%s() path = %q on error, want empty", name, got)
	}
}

func overrideWant(root string) map[string]string {
	return map[string]string{
		"ConfigDir":        root,
		"SoloInstancesDir": filepath.Join(root, "instances"),
		"ProgramPath":      filepath.Join(root, "bin", programName),
		"TeamDataDir":      filepath.Join(root, "team"),
	}
}

func TestJobboardHomePutsEveryLocationUnderIt(t *testing.T) {
	root := t.TempDir()
	clearOSEnv(t)
	t.Setenv(HomeEnv, root)
	assertPaths(t, overrideWant(root))
}

func TestJobboardHomeWinsOverOSLocations(t *testing.T) {
	root := t.TempDir()
	setOSEnv(t, t.TempDir())
	t.Setenv(HomeEnv, root)
	assertPaths(t, overrideWant(root))
}

func TestRelativeJobboardHomeResolvesAgainstWorkingDir(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	t.Setenv(HomeEnv, "portable")
	got, err := ConfigDir()
	if err != nil {
		t.Fatalf("ConfigDir() error = %v", err)
	}
	want, err := filepath.Abs("portable")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("ConfigDir() = %q, want %q", got, want)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("ConfigDir() = %q, want an absolute path", got)
	}
}

func TestEmptyJobboardHomeUsesOSLocations(t *testing.T) {
	base := t.TempDir()
	setOSEnv(t, base)
	t.Setenv(HomeEnv, "")
	assertPaths(t, osWant(base))
}
