//go:build windows

package fsperm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func ownerSIDs(t *testing.T) []*windows.SID {
	t.Helper()
	sids, err := OwnerSIDs()
	if err != nil {
		t.Fatal(err)
	}
	return sids
}

func readDACL(t *testing.T, path string) DACL {
	t.Helper()
	d, err := ReadDACL(path)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func checkEntries(t *testing.T, path string, d DACL, sids []*windows.SID, flags []string) {
	t.Helper()
	if !d.HoldsExactly(sids) {
		t.Errorf("%s DACL entries = %+v, want exactly the current user, SYSTEM and Administrators", path, d.Entries)
	}
	for _, e := range d.Entries {
		if e.Type != "A" || e.Rights != "FA" || !slices.Equal(e.SortedFlags(), flags) {
			t.Errorf("%s entry %s = type %q rights %q flags %v, want A FA %v", path, e.SID, e.Type, e.Rights, e.Flags, flags)
		}
	}
}

func TestOwnerSIDsAreUserSystemAndAdministrators(t *testing.T) {
	sids := ownerSIDs(t)
	if len(sids) != 3 {
		t.Fatalf("got %d SIDs, want 3", len(sids))
	}
	if got := sids[1].String(); got != "S-1-5-18" {
		t.Errorf("SYSTEM SID = %s, want S-1-5-18", got)
	}
	if got := sids[2].String(); got != "S-1-5-32-544" {
		t.Errorf("Administrators SID = %s, want S-1-5-32-544", got)
	}
}

func TestOwnerOnlyDirSetsAProtectedInheritableDACL(t *testing.T) {
	sids := ownerSIDs(t)
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if readDACL(t, dir).Protected {
		t.Fatal("a new folder already has a protected DACL; the test cannot tell the change")
	}
	changed, err := OwnerOnlyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Error("changed = false on a folder that inherited its parent's DACL")
	}
	d := readDACL(t, dir)
	if !d.Protected {
		t.Errorf("%s DACL is not protected", dir)
	}
	checkEntries(t, dir, d, sids, []string{"CI", "OI"})

	changed, err = OwnerOnlyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("changed = true on a folder that is already owner-only")
	}

	child := filepath.Join(dir, "child.txt")
	if err := os.WriteFile(child, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cd := readDACL(t, child)
	if cd.Protected {
		t.Errorf("%s DACL is protected, want inherited", child)
	}
	checkEntries(t, child, cd, sids, []string{"ID"})

	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	checkEntries(t, sub, readDACL(t, sub), sids, []string{"CI", "ID", "OI"})
}

func TestOwnerOnlyFileSetsAProtectedDACL(t *testing.T) {
	sids := ownerSIDs(t)
	file := filepath.Join(t.TempDir(), "instance.json")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := OwnerOnlyFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Error("changed = false on a file that inherited its folder's DACL")
	}
	d := readDACL(t, file)
	if !d.Protected {
		t.Errorf("%s DACL is not protected", file)
	}
	checkEntries(t, file, d, sids, nil)
	if changed, err := OwnerOnlyFile(file); err != nil || changed {
		t.Errorf("second OwnerOnlyFile = %v, %v, want false, nil", changed, err)
	}
}

func TestOwnerOnlyDirTightensAWiderDACL(t *testing.T) {
	sids := ownerSIDs(t)
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	wide, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: fileAllAccess,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       dirInheritance,
		Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(users)},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, wide, nil); err != nil {
		t.Fatal(err)
	}
	changed, err := OwnerOnlyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Error("changed = false on a folder that grants Users full control")
	}
	d := readDACL(t, dir)
	if !d.Protected {
		t.Errorf("%s DACL is not protected", dir)
	}
	checkEntries(t, dir, d, sids, []string{"CI", "OI"})
}

func TestOwnerOnlyDirFailsOnAMissingPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := OwnerOnlyDir(missing); err == nil {
		t.Fatal("OwnerOnlyDir on a missing path = nil, want an error")
	} else if !strings.Contains(err.Error(), missing) {
		t.Errorf("error %q does not name the path", err)
	}
}

func TestParseDACL(t *testing.T) {
	d, err := ParseDACL("O:BAD:PAI(A;OICI;FA;;;SY)(A;ID;0x1200a9;;;BA)")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Protected || len(d.Entries) != 2 {
		t.Fatalf("got %+v, want protected with 2 entries", d)
	}
	if e := d.Entries[0]; e.SID.String() != "S-1-5-18" || e.Rights != "FA" || !slices.Equal(e.SortedFlags(), []string{"CI", "OI"}) {
		t.Errorf("entry 0 = %+v", e)
	}
	if e := d.Entries[1]; e.SID.String() != "S-1-5-32-544" || e.Rights != "0x1200a9" || !slices.Equal(e.Flags, []string{"ID"}) {
		t.Errorf("entry 1 = %+v", e)
	}
	if d, err := ParseDACL("D:AI(A;;FA;;;WD)"); err != nil || d.Protected {
		t.Errorf("unprotected DACL = %+v, %v", d, err)
	}
	if _, err := ParseDACL("O:BA"); err == nil {
		t.Error("no DACL parsed without an error")
	}
	if _, err := ParseDACL("D:P(A;OICI;FA;;;SY"); err == nil {
		t.Error("unterminated entry parsed without an error")
	}
}
