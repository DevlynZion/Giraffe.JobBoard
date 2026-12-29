package credstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
)

const (
	maxFileSize                  = 1 << 20
	ownerOnlyDirMode os.FileMode = 0o700
)

var errFileTooLarge = errors.New("credstore: credentials file would exceed 1 MiB")

type FileStore struct {
	mu     sync.Mutex
	path   string
	notice io.Writer
}

func NewFileStore(path string, notice io.Writer) *FileStore {
	return &FileStore{path: path, notice: notice}
}

func (f *FileStore) Path() string {
	return f.path
}

func (f *FileStore) lockPath() string {
	return f.path + ".lock"
}

func (f *FileStore) Get(service, key string) (string, error) {
	secrets, err := f.read()
	if err != nil {
		return "", err
	}
	secret, ok := secrets[service][key]
	if !ok {
		return "", ErrNotFound
	}
	return secret, nil
}

func (f *FileStore) Keys(service string) ([]string, error) {
	secrets, err := f.read()
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(secrets[service])), nil
}

func (f *FileStore) read() (map[string]map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := os.Lstat(filepath.Dir(f.path)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	unlock, err := lockFile(f.lockPath(), false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	secrets, _, err := f.load()
	return secrets, err
}

func (f *FileStore) Set(service, key, secret string) error {
	created := false
	err := f.update(func(secrets map[string]map[string]string, existed bool) error {
		setSecret(secrets, service, key, secret)
		created = !existed
		return nil
	})
	if err != nil {
		return err
	}
	if created && f.notice != nil {
		_, _ = fmt.Fprintf(f.notice, "jobboard: no Secret Service is available; credentials are stored in %s (mode 0600)\n", f.path)
	}
	return nil
}

func (f *FileStore) Delete(service, key string) error {
	return f.update(func(secrets map[string]map[string]string, _ bool) error {
		return deleteSecret(secrets, service, key)
	})
}

func (f *FileStore) update(change func(secrets map[string]map[string]string, existed bool) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.ensureDir(); err != nil {
		return err
	}
	unlock, err := lockFile(f.lockPath(), true)
	if err != nil {
		return err
	}
	defer unlock()
	secrets, existed, err := f.load()
	if err != nil {
		return err
	}
	if err := change(secrets, existed); err != nil {
		return err
	}
	return f.save(secrets)
}

func (f *FileStore) ensureDir() error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a folder", ErrInsecureFile, dir)
	}
	if info.Mode().Perm() == ownerOnlyDirMode {
		return nil
	}
	folder, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	return folder.Chmod(ownerOnlyDirMode)
}

func (f *FileStore) load() (map[string]map[string]string, bool, error) {
	secrets := map[string]map[string]string{}
	linkInfo, err := os.Lstat(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return secrets, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !linkInfo.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%w: %s is not a regular file", ErrInsecureFile, f.path)
	}
	file, err := os.Open(f.path)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, true, err
	}
	if !os.SameFile(linkInfo, info) || !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%w: %s changed while it was opened", ErrInsecureFile, f.path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, true, fmt.Errorf("%w: %s has mode %04o", ErrInsecureFile, f.path, info.Mode().Perm())
	}
	if !ownedByCurrentUser(info) {
		return nil, true, fmt.Errorf("%w: %s is owned by another user", ErrInsecureFile, f.path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFileSize+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxFileSize {
		return nil, true, fmt.Errorf("credstore: %s is larger than %d bytes", f.path, maxFileSize)
	}
	if len(data) == 0 {
		return secrets, true, nil
	}
	if err := json.Unmarshal(data, &secrets); err != nil {
		return nil, true, fmt.Errorf("credstore: %s: %w", f.path, err)
	}
	if secrets == nil {
		secrets = map[string]map[string]string{}
	}
	return secrets, true, nil
}

func (f *FileStore) save(secrets map[string]map[string]string) error {
	data, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxFileSize {
		return errFileTooLarge
	}
	dir := filepath.Dir(f.path)
	tmp, err := os.CreateTemp(dir, ".credentials-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, f.path); err != nil {
		return err
	}
	return syncDir(dir)
}
