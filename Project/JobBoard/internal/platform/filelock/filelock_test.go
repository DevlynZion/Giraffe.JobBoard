package filelock

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestTryLockHasOneHolderAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	for range 2 {
		release, err := TryLock(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := TryLock(path); !errors.Is(err, ErrLocked) {
			t.Fatalf("a second TryLock = %v, want ErrLocked", err)
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTryLockNeedsAFolder(t *testing.T) {
	if _, err := TryLock(filepath.Join(t.TempDir(), "missing", "x.lock")); err == nil || errors.Is(err, ErrLocked) {
		t.Errorf("TryLock in a missing folder = %v", err)
	}
}
