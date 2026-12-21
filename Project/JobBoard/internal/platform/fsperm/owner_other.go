//go:build !windows

package fsperm

import (
	"fmt"
	"io/fs"
	"os"
)

const (
	ownerOnlyDirMode  fs.FileMode = 0o700
	ownerOnlyFileMode fs.FileMode = 0o600
)

func OwnerOnlyDir(path string) (bool, error) {
	return setMode(path, ownerOnlyDirMode)
}

func OwnerOnlyFile(path string) (bool, error) {
	return setMode(path, ownerOnlyFileMode)
}

func setMode(path string, mode fs.FileMode) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, fmt.Errorf("fsperm: set owner-only permissions on %s: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return false, fmt.Errorf("fsperm: set owner-only permissions on %s: %w", path, err)
	}
	return info.Mode().Perm()&^mode != 0, nil
}
