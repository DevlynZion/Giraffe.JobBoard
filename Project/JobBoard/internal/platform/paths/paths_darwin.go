package paths

import "path/filepath"

const programName = appName

func configDir() (string, error) {
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", appName), nil
}

func soloInstancesDir() (string, error) {
	config, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(config, "instances"), nil
}

func programPath() (string, error) {
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", programName), nil
}

func teamDataDir() (string, error) {
	return filepath.Join("/Library", "Application Support", appName), nil
}
