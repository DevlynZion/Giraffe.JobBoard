package paths

import (
	"path/filepath"
	"testing"
)

func setOSEnv(t *testing.T, base string) {
	t.Helper()
	t.Setenv("APPDATA", filepath.Join(base, "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(base, "Local"))
	t.Setenv("ProgramData", filepath.Join(base, "ProgramData"))
}

func clearOSEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("ProgramData", "")
}

func osWant(base string) map[string]string {
	return map[string]string{
		"ConfigDir":        filepath.Join(base, "Roaming", "jobboard"),
		"SoloInstancesDir": filepath.Join(base, "Local", "jobboard", "instances"),
		"ProgramPath":      filepath.Join(base, "Local", "Programs", "jobboard", "jobboard.exe"),
		"TeamDataDir":      filepath.Join(base, "ProgramData", "jobboard"),
	}
}

func TestWindowsLocations(t *testing.T) {
	t.Setenv(HomeEnv, "")
	t.Setenv("APPDATA", `C:\Users\ada\AppData\Roaming`)
	t.Setenv("LOCALAPPDATA", `C:\Users\ada\AppData\Local`)
	t.Setenv("ProgramData", `C:\ProgramData`)
	assertPaths(t, map[string]string{
		"ConfigDir":        `C:\Users\ada\AppData\Roaming\jobboard`,
		"SoloInstancesDir": `C:\Users\ada\AppData\Local\jobboard\instances`,
		"ProgramPath":      `C:\Users\ada\AppData\Local\Programs\jobboard\jobboard.exe`,
		"TeamDataDir":      `C:\ProgramData\jobboard`,
	})
}

func TestWindowsLocationsFollowEnvVars(t *testing.T) {
	base := t.TempDir()
	t.Setenv(HomeEnv, "")
	setOSEnv(t, base)
	assertPaths(t, osWant(base))
}

func TestWindowsMissingEnvVarIsNotFound(t *testing.T) {
	t.Setenv(HomeEnv, "")
	clearOSEnv(t)
	for _, loc := range locations {
		assertNotFound(t, loc.name, loc.resolve)
	}
}

func TestWindowsRelativeEnvVarIsNotFound(t *testing.T) {
	t.Setenv(HomeEnv, "")
	t.Setenv("APPDATA", `Roaming`)
	t.Setenv("LOCALAPPDATA", `Local`)
	t.Setenv("ProgramData", `ProgramData`)
	for _, loc := range locations {
		assertNotFound(t, loc.name, loc.resolve)
	}
}
