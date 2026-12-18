package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	HomeEnv = "JOBBOARD_HOME"
	appName = "jobboard"
)

var ErrNotFound = errors.New("paths: location not found")

func ConfigDir() (string, error) {
	if root, ok, err := overrideRoot(); ok || err != nil {
		return root, err
	}
	return configDir()
}

func SoloInstancesDir() (string, error) {
	if root, ok, err := overrideRoot(); ok || err != nil {
		return joinIfFound(root, err, "instances")
	}
	return soloInstancesDir()
}

func ProgramPath() (string, error) {
	if root, ok, err := overrideRoot(); ok || err != nil {
		return joinIfFound(root, err, "bin", programName)
	}
	return programPath()
}

func TeamDataDir() (string, error) {
	if root, ok, err := overrideRoot(); ok || err != nil {
		return joinIfFound(root, err, "team")
	}
	return teamDataDir()
}

func overrideRoot() (string, bool, error) {
	value := os.Getenv(HomeEnv)
	if value == "" {
		return "", false, nil
	}
	root, err := filepath.Abs(value)
	if err != nil {
		return "", true, fmt.Errorf("%w: %s %q: %w", ErrNotFound, HomeEnv, value, err)
	}
	return root, true, nil
}

func joinIfFound(root string, err error, elem ...string) (string, error) {
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{root}, elem...)...), nil
}
