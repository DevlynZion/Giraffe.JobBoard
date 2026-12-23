package service

import (
	"fmt"
	"os"
	"strconv"
)

func Open() (Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("service: home folder: %w", err)
	}
	return launchAgents{run: runProgram, home: home, userID: strconv.Itoa(os.Getuid())}, nil
}
