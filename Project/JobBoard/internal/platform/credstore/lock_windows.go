//go:build windows

package credstore

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func lockFile(path string, exclusive bool) (func(), error) {
	file, err := os.OpenFile(filepath.Clean(path), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	handle := windows.Handle(file.Fd())
	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if err := windows.LockFileEx(handle, flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = windows.UnlockFileEx(handle, 0, 1, 0, &windows.Overlapped{})
		_ = file.Close()
	}, nil
}

func ownedByCurrentUser(os.FileInfo) bool {
	return true
}

func syncDir(string) error {
	return nil
}
