package credstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestFileStoreConcurrentWritersAcrossInstancesKeepEveryKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobboard", "credentials.json")
	const writers = 20
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = NewFileStore(path, nil).Set(Service, WorktreeKey(fmt.Sprint(i)), fmt.Sprint("token-", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Set %d: %v", i, err)
		}
	}
	reader := NewFileStore(path, nil)
	for i := range writers {
		got, err := reader.Get(Service, WorktreeKey(fmt.Sprint(i)))
		if err != nil || got != fmt.Sprint("token-", i) {
			t.Fatalf("key %d: got %q, %v", i, got, err)
		}
	}
}

func TestFileStoreConcurrentReadersAndWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobboard", "credentials.json")
	if err := NewFileStore(path, nil).Set(Service, "stable", "value"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 20 {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			errs <- NewFileStore(path, nil).Set(Service, fmt.Sprint("k", i), "v")
		}(i)
		go func() {
			defer wg.Done()
			got, err := NewFileStore(path, nil).Get(Service, "stable")
			if err == nil && got != "value" {
				err = fmt.Errorf("got %q", got)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestFileStoreGetWithoutFolderCreatesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobboard")
	if _, err := NewFileStore(filepath.Join(dir, "credentials.json"), nil).Get(Service, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("folder created by Get: %v", err)
	}
}

func TestFileStoreTightensExistingFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits are not enforced on Windows")
	}
	dir := filepath.Join(t.TempDir(), "jobboard")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	wide := os.FileMode(0o755)
	if err := os.Chmod(dir, wide); err != nil {
		t.Fatal(err)
	}
	if err := NewFileStore(filepath.Join(dir, "credentials.json"), nil).Set(Service, "k", "v"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir mode: got %04o, want 0700", perm)
	}
}

func TestFileStoreRefusesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs extra privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"jobboard":{"k":"v"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "credentials.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(path, nil).Get(Service, "k"); !errors.Is(err, ErrInsecureFile) {
		t.Fatalf("got %v, want ErrInsecureFile", err)
	}
}

func TestFileStoreRefusesDirectoryInPlaceOfFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(path, nil).Get(Service, "k"); !errors.Is(err, ErrInsecureFile) {
		t.Fatalf("got %v, want ErrInsecureFile", err)
	}
}

func TestFileStoreRefusesWriteBeyondSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobboard", "credentials.json")
	s := NewFileStore(path, nil)
	if err := s.Set(Service, "small", "v"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(Service, "big", strings.Repeat("x", maxFileSize)); !errors.Is(err, errFileTooLarge) {
		t.Fatalf("got %v, want errFileTooLarge", err)
	}
	got, err := s.Get(Service, "small")
	if err != nil || got != "v" {
		t.Fatalf("store unusable after refused write: %q, %v", got, err)
	}
	if _, err := s.Get(Service, "big"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oversized secret stored: %v", err)
	}
}
