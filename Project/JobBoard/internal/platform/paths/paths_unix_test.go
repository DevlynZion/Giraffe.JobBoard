//go:build !windows && !darwin

package paths

import (
	"path/filepath"
	"testing"
)

func setOSEnv(t *testing.T, base string) {
	t.Helper()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
}

func clearOSEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
}

func osWant(base string) map[string]string {
	return map[string]string{
		"ConfigDir":        filepath.Join(base, ".config", "jobboard"),
		"SoloInstancesDir": filepath.Join(base, ".local", "share", "jobboard", "instances"),
		"ProgramPath":      filepath.Join(base, ".local", "bin", "jobboard"),
		"TeamDataDir":      "/var/lib/jobboard",
	}
}

func TestLinuxLocations(t *testing.T) {
	t.Setenv(HomeEnv, "")
	setOSEnv(t, "/home/ada")
	assertPaths(t, map[string]string{
		"ConfigDir":        "/home/ada/.config/jobboard",
		"SoloInstancesDir": "/home/ada/.local/share/jobboard/instances",
		"ProgramPath":      "/home/ada/.local/bin/jobboard",
		"TeamDataDir":      "/var/lib/jobboard",
	})
}

func TestLinuxLocationsFollowHome(t *testing.T) {
	base := t.TempDir()
	t.Setenv(HomeEnv, "")
	setOSEnv(t, base)
	assertPaths(t, osWant(base))
}

func TestLinuxRespectsXDG(t *testing.T) {
	base := t.TempDir()
	config := filepath.Join(base, "xdg-config")
	data := filepath.Join(base, "xdg-data")
	t.Setenv(HomeEnv, "")
	setOSEnv(t, base)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_DATA_HOME", data)
	assertPaths(t, map[string]string{
		"ConfigDir":        filepath.Join(config, "jobboard"),
		"SoloInstancesDir": filepath.Join(data, "jobboard", "instances"),
		"ProgramPath":      filepath.Join(base, ".local", "bin", "jobboard"),
		"TeamDataDir":      "/var/lib/jobboard",
	})
}

func TestLinuxXDGWorksWithoutHome(t *testing.T) {
	base := t.TempDir()
	t.Setenv(HomeEnv, "")
	clearOSEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "c"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "d"))
	cases := []struct {
		name    string
		resolve func() (string, error)
		want    string
	}{
		{"ConfigDir", ConfigDir, filepath.Join(base, "c", "jobboard")},
		{"SoloInstancesDir", SoloInstancesDir, filepath.Join(base, "d", "jobboard", "instances")},
	}
	for _, c := range cases {
		got, err := c.resolve()
		if err != nil || got != c.want {
			t.Errorf("%s() = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	assertNotFound(t, "ProgramPath", ProgramPath)
}

func TestLinuxRelativeXDGIsIgnored(t *testing.T) {
	base := t.TempDir()
	t.Setenv(HomeEnv, "")
	setOSEnv(t, base)
	t.Setenv("XDG_CONFIG_HOME", "relative/config")
	t.Setenv("XDG_DATA_HOME", "relative/data")
	assertPaths(t, osWant(base))
}

func TestLinuxMissingHomeIsNotFound(t *testing.T) {
	t.Setenv(HomeEnv, "")
	clearOSEnv(t)
	assertNotFound(t, "ConfigDir", ConfigDir)
	assertNotFound(t, "SoloInstancesDir", SoloInstancesDir)
	assertNotFound(t, "ProgramPath", ProgramPath)
}
