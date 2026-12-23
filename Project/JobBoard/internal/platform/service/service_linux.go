package service

import (
	"fmt"
	"os"
)

func Open() (Manager, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("service: configuration folder: %w", err)
	}
	return userUnits{run: runProgram, configDir: config}, nil
}
