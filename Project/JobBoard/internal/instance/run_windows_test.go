//go:build windows

package instance

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestRunSetsOwnerOnlyDACLs(t *testing.T) {
	sids, err := fsperm.OwnerSIDs()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path      string
		protected bool
		flags     []string
	}{
		{dir, true, []string{"CI", "OI"}},
		{filepath.Join(dir, SecretsDirName), true, []string{"CI", "OI"}},
		{filepath.Join(dir, FileName), true, nil},
		{BootstrapCodePath(dir), true, nil},
		{filepath.Join(dir, store.TaskFileName), false, []string{"ID"}},
		{filepath.Join(dir, store.SecurityFileName), false, []string{"ID"}},
	}
	for _, c := range cases {
		d, err := fsperm.ReadDACL(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if d.Protected != c.protected {
			t.Errorf("%s protected = %v, want %v", c.path, d.Protected, c.protected)
		}
		if !d.HoldsExactly(sids) {
			t.Errorf("%s DACL entries = %+v, want exactly the current user, SYSTEM and Administrators", c.path, d.Entries)
		}
		for _, e := range d.Entries {
			if e.Type != "A" || e.Rights != "FA" || !slices.Equal(e.SortedFlags(), c.flags) {
				t.Errorf("%s entry %s = type %q rights %q flags %v, want A FA %v", c.path, e.SID, e.Type, e.Rights, e.Flags, c.flags)
			}
		}
	}
}
