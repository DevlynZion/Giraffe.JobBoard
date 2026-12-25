package store

import (
	"io/fs"
	"os"
	pathpkg "path"
	"strings"
	"testing"
)

func TestOnlyTheStoreUsesTheConnectionOfQueries(t *testing.T) {
	module := os.DirFS("../..")
	found := 0
	err := fs.WalkDir(module, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, err := fs.ReadFile(module, path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(data), ".Connection(") && !strings.Contains(string(data), ".Connection)") {
			return nil
		}
		found++
		if dir := pathpkg.Dir(path); dir != "internal/store" {
			t.Errorf("%s uses Queries.Connection; only internal/store may run its own statements", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Error("found no use of Queries.Connection in the store")
	}
}
