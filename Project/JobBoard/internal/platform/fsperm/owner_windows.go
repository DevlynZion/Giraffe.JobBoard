//go:build windows

package fsperm

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	fileAllAccess  = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	dirInheritance = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
)

var errNoDACL = errors.New("no DACL")

func OwnerOnlyDir(path string) (bool, error) {
	return setOwnerOnly(path, dirInheritance)
}

func OwnerOnlyFile(path string) (bool, error) {
	return setOwnerOnly(path, windows.NO_INHERITANCE)
}

func setOwnerOnly(path string, inheritance uint32) (bool, error) {
	changed, err := applyOwnerOnly(path, inheritance)
	if err != nil {
		return false, fmt.Errorf("fsperm: set owner-only permissions on %s: %w", path, err)
	}
	return changed, nil
}

func applyOwnerOnly(path string, inheritance uint32) (bool, error) {
	sids, err := OwnerSIDs()
	if err != nil {
		return false, err
	}
	current, err := ReadDACL(path)
	if err != nil {
		return false, err
	}
	if current.isOwnerOnly(sids, inheritance) {
		return false, nil
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(sids))
	for _, sid := range sids {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileAllAccess,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return false, err
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, nil, nil, acl, nil); err != nil {
		return false, err
	}
	return true, nil
}

func OwnerSIDs() ([]*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("read the current user: %w", err)
	}
	userSID, err := user.User.Sid.Copy()
	if err != nil {
		return nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	sids := []*windows.SID{userSID}
	for _, sid := range []*windows.SID{system, admins} {
		if !sid.Equals(userSID) {
			sids = append(sids, sid)
		}
	}
	return sids, nil
}

type ACE struct {
	Type   string
	Flags  []string
	Rights string
	SID    *windows.SID
}

type DACL struct {
	Protected bool
	Entries   []ACE
}

func ReadDACL(path string) (DACL, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return DACL{}, err
	}
	return ParseDACL(sd.String())
}

func ParseDACL(sddl string) (DACL, error) {
	start := strings.Index(sddl, "D:")
	if start < 0 {
		return DACL{}, errNoDACL
	}
	rest := sddl[start+2:]
	head := rest
	if open := strings.IndexByte(rest, '('); open >= 0 {
		head, rest = rest[:open], rest[open:]
	} else {
		rest = ""
	}
	d := DACL{Protected: strings.Contains(head, "P")}
	for strings.HasPrefix(rest, "(") {
		closing := strings.IndexByte(rest, ')')
		if closing < 0 {
			return DACL{}, fmt.Errorf("parse DACL %q: unterminated entry", sddl)
		}
		fields := strings.Split(rest[1:closing], ";")
		if len(fields) < 6 {
			return DACL{}, fmt.Errorf("parse DACL %q: entry has %d fields", sddl, len(fields))
		}
		sid, err := windows.StringToSid(fields[5])
		if err != nil {
			return DACL{}, fmt.Errorf("parse DACL %q: SID %q: %w", sddl, fields[5], err)
		}
		d.Entries = append(d.Entries, ACE{Type: fields[0], Flags: splitFlags(fields[1]), Rights: fields[2], SID: sid})
		rest = rest[closing+1:]
	}
	return d, nil
}

func splitFlags(s string) []string {
	var flags []string
	for i := 0; i+2 <= len(s); i += 2 {
		flags = append(flags, s[i:i+2])
	}
	return flags
}

func (d DACL) isOwnerOnly(sids []*windows.SID, inheritance uint32) bool {
	if !d.Protected || len(d.Entries) != len(sids) {
		return false
	}
	want := []string{"CI", "OI"}
	if inheritance == windows.NO_INHERITANCE {
		want = nil
	}
	for _, e := range d.Entries {
		if e.Type != "A" || e.Rights != "FA" || !slices.Equal(e.SortedFlags(), want) {
			return false
		}
	}
	return d.HoldsExactly(sids)
}

func (e ACE) SortedFlags() []string {
	flags := slices.Clone(e.Flags)
	slices.Sort(flags)
	return flags
}

func (d DACL) HoldsExactly(sids []*windows.SID) bool {
	if len(d.Entries) != len(sids) {
		return false
	}
	seen := make([]bool, len(sids))
	for _, e := range d.Entries {
		found := false
		for i, sid := range sids {
			if !seen[i] && e.SID.Equals(sid) {
				seen[i] = true
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
