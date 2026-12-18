package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

const programName = appName + ".exe"

func configDir() (string, error) {
	appData, err := absEnv("APPDATA")
	if err != nil {
		return "", err
	}
	return filepath.Join(appData, appName), nil
}

func soloInstancesDir() (string, error) {
	localAppData, err := absEnv("LOCALAPPDATA")
	if err != nil {
		return "", err
	}
	return filepath.Join(localAppData, appName, "instances"), nil
}

func programPath() (string, error) {
	localAppData, err := absEnv("LOCALAPPDATA")
	if err != nil {
		return "", err
	}
	return filepath.Join(localAppData, "Programs", appName, programName), nil
}

func teamDataDir() (string, error) {
	programData, err := absEnv("ProgramData")
	if err != nil {
		return "", err
	}
	return filepath.Join(programData, appName), nil
}

func absEnv(name string) (string, error) {
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("%w: %s is not set", ErrNotFound, name)
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("%w: %s %q is not an absolute path", ErrNotFound, name, value)
	}
	return value, nil
}
