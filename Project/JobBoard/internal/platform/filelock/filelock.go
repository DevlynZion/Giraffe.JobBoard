package filelock

import (
	"errors"
	"os"
	"path/filepath"
)

const fileMode = 0o600

var ErrLocked = errors.New("the lock is held by another process")

func TryLock(path string) (release func() error, err error) {
	file, err := os.OpenFile(filepath.Clean(path), os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		return nil, err
	}
	if err := tryLock(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file.Close, nil
}
