//go:build !windows

package fsperm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerOnlyDirSetsMode0700(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	changed, err := OwnerOnlyDir(dir)
	if err != nil || !changed {
		t.Fatalf("OwnerOnlyDir = %v, %v, want true, nil", changed, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("mode = %o, want 700", mode)
	}
	if changed, err := OwnerOnlyDir(dir); err != nil || changed {
		t.Errorf("second OwnerOnlyDir = %v, %v, want false, nil", changed, err)
	}
}

func TestOwnerOnlyFileSetsMode0600(t *testing.T) {
	file := filepath.Join(t.TempDir(), "instance.json")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := OwnerOnlyFile(file)
	if err != nil || !changed {
		t.Fatalf("OwnerOnlyFile = %v, %v, want true, nil", changed, err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 600", mode)
	}
}

func TestOwnerOnlyDirFailsOnAMissingPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := OwnerOnlyDir(missing); err == nil {
		t.Fatal("OwnerOnlyDir on a missing path = nil, want an error")
	} else if !strings.Contains(err.Error(), missing) {
		t.Errorf("error %q does not name the path", err)
	}
}
