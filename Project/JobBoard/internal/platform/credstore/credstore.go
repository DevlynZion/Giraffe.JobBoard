package credstore

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

const Service = "jobboard"

const probeKey = "probe/secret-service"

var (
	ErrNotFound     = errors.New("credstore: secret not found")
	ErrInsecureFile = errors.New("credstore: credentials file permissions are wider than 0600")
)

type Store interface {
	Get(service, key string) (string, error)
	Set(service, key, secret string) error
	Delete(service, key string) error
	Keys(service string) ([]string, error)
}

func InstanceKeys(instanceUID string) string {
	return "instance/" + instanceUID + "/"
}

func HumanKey(instanceUID string) string {
	return InstanceKeys(instanceUID) + "human"
}

func EnrollKey(instanceUID, boardKey string) string {
	return InstanceKeys(instanceUID) + "enroll/" + boardKey
}

func WorktreeKey(worktreeUID string) string {
	return "worktree/" + worktreeUID
}

func Open() (Store, error) {
	return open(runtime.GOOS, Keyring{}, FallbackPath, os.Stderr)
}

func FallbackPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "jobboard", "credentials.json"), nil
}

func open(goos string, keyring Store, fallbackPath func() (string, error), notice io.Writer) (Store, error) {
	if goos != "linux" {
		return keyring, nil
	}
	if _, err := keyring.Get(Service, probeKey); err == nil || errors.Is(err, ErrNotFound) {
		return keyring, nil
	}
	path, err := fallbackPath()
	if err != nil {
		return nil, err
	}
	return NewFileStore(path, notice), nil
}
