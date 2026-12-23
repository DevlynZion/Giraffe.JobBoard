package service

import (
	"fmt"
	"os/user"
)

func Open() (Manager, error) {
	current, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("service: current user: %w", err)
	}
	return scheduledTasks{run: runProgram, userID: current.Uid}, nil
}
