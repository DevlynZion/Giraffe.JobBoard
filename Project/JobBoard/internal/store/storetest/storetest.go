package storetest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

var migratedFiles = sync.OnceValues(migrateOnce)

func DataDir(t testing.TB) string {
	t.Helper()
	files, err := migratedFiles()
	if err != nil {
		t.Fatalf("storetest: %v", err)
	}
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatalf("storetest: %v", err)
		}
	}
	return dir
}

func migrateOnce() (files map[string][]byte, err error) {
	dir, err := os.MkdirTemp("", "jobboard-storetest-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test"})
	if err != nil {
		return nil, err
	}
	if err := st.Close(); err != nil {
		return nil, err
	}
	return readClosedStore(os.DirFS(dir))
}

func readClosedStore(dir fs.FS) (map[string][]byte, error) {
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, entry := range entries {
		name := entry.Name()
		if name != store.TaskFileName && name != store.SecurityFileName {
			return nil, fmt.Errorf("the closed store left %s behind", name)
		}
		if files[name], err = fs.ReadFile(dir, name); err != nil {
			return nil, err
		}
	}
	return files, nil
}
