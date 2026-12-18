package credstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

const maxFileSize = 1 << 20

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

func (f *FileStore) Get(service, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	secrets, _, err := f.load()
	if err != nil {
		return "", err
	}
	secret, ok := secrets[service][key]
	if !ok {
		return "", ErrNotFound
	}
	return secret, nil
}

func (f *FileStore) Set(service, key, secret string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	secrets, existed, err := f.load()
	if err != nil {
		return err
	}
	setSecret(secrets, service, key, secret)
	if err := f.save(secrets); err != nil {
		return err
	}
	if !existed && f.notice != nil {
		_, _ = fmt.Fprintf(f.notice, "jobboard: no Secret Service is available; credentials are stored in %s (mode 0600)\n", f.path)
	}
	return nil
}

func (f *FileStore) Delete(service, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	secrets, _, err := f.load()
	if err != nil {
		return err
	}
	if err := deleteSecret(secrets, service, key); err != nil {
		return err
	}
	return f.save(secrets)
}

func (f *FileStore) load() (map[string]map[string]string, bool, error) {
	secrets := map[string]map[string]string{}
	file, err := os.Open(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return secrets, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, true, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("credstore: %s is not a regular file", f.path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, true, fmt.Errorf("%w: %s has mode %04o", ErrInsecureFile, f.path, info.Mode().Perm())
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
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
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
	return os.Rename(tmpName, f.path)
}
