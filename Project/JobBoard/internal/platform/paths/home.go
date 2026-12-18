//go:build !windows

package paths

import (
	"fmt"
	"os"
)

func homeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: home directory: %w", ErrNotFound, err)
	}
	return home, nil
}
