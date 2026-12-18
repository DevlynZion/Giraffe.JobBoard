package paths

import (
	"path/filepath"
	"testing"
)

func setOSEnv(t *testing.T, base string) {
	t.Helper()
	t.Setenv("HOME", base)
}

func clearOSEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", "")
}

func osWant(base string) map[string]string {
	return map[string]string{
		"ConfigDir":        filepath.Join(base, "Library", "Application Support", "jobboard"),
		"SoloInstancesDir": filepath.Join(base, "Library", "Application Support", "jobboard", "instances"),
		"ProgramPath":      filepath.Join(base, ".local", "bin", "jobboard"),
		"TeamDataDir":      "/Library/Application Support/jobboard",
	}
}

func TestDarwinLocations(t *testing.T) {
	t.Setenv(HomeEnv, "")
	t.Setenv("HOME", "/Users/ada")
	assertPaths(t, map[string]string{
		"ConfigDir":        "/Users/ada/Library/Application Support/jobboard",
		"SoloInstancesDir": "/Users/ada/Library/Application Support/jobboard/instances",
		"ProgramPath":      "/Users/ada/.local/bin/jobboard",
		"TeamDataDir":      "/Library/Application Support/jobboard",
	})
}

func TestDarwinLocationsFollowHome(t *testing.T) {
	base := t.TempDir()
	t.Setenv(HomeEnv, "")
	setOSEnv(t, base)
	assertPaths(t, osWant(base))
}

func TestDarwinIgnoresXDG(t *testing.T) {
	base := t.TempDir()
	t.Setenv(HomeEnv, "")
	setOSEnv(t, base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "xdg-data"))
	assertPaths(t, osWant(base))
}

func TestDarwinMissingHomeIsNotFound(t *testing.T) {
	t.Setenv(HomeEnv, "")
	clearOSEnv(t)
	assertNotFound(t, "ConfigDir", ConfigDir)
	assertNotFound(t, "SoloInstancesDir", SoloInstancesDir)
	assertNotFound(t, "ProgramPath", ProgramPath)
}
