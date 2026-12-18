//go:build !windows && !darwin

package paths

import (
	"os"
	"path/filepath"
)

const programName = appName

func configDir() (string, error) {
	base, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(base, appName), nil
}

func soloInstancesDir() (string, error) {
	base, err := xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share"))
	if err != nil {
		return "", err
	}
	return filepath.Join(base, appName, "instances"), nil
}

func programPath() (string, error) {
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", programName), nil
}

func teamDataDir() (string, error) {
	return filepath.Join("/var", "lib", appName), nil
}

func xdgDir(name, homeRelative string) (string, error) {
	if value := os.Getenv(name); filepath.IsAbs(value) {
		return value, nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, homeRelative), nil
}
