package userpath

import (
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const folder = `C:\Users\ada\AppData\Local\Programs\jobboard`

func privateKey(t *testing.T) registry.Key {
	t.Helper()
	file, err := windows.UTF16PtrFromString(filepath.Join(t.TempDir(), "private.hiv"))
	if err != nil {
		t.Fatal(err)
	}
	var key registry.Key
	status, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegLoadAppKeyW").Call(
		uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(&key)), registry.ALL_ACCESS, 1, 0)
	if status != 0 {
		t.Fatalf("a private registry file cannot be loaded: %v", windows.Errno(status))
	}
	t.Cleanup(func() { _ = key.Close() })
	return key
}

func TestRemoveFromPath(t *testing.T) {
	t.Setenv("JOBBOARD_TEST_LOCAL", `C:\Users\ada\AppData\Local`)
	for name, tc := range map[string]struct {
		path, want string
		removed    bool
	}{
		"last":              {`%USERPROFILE%\go\bin;C:\tools;` + folder, `%USERPROFILE%\go\bin;C:\tools`, true},
		"first":             {folder + `;C:\tools`, `C:\tools`, true},
		"only":              {folder, "", true},
		"twice":             {folder + `;C:\tools;` + folder, `C:\tools`, true},
		"other spelling":    {`C:\tools;"c:\users\ADA\AppData\Local\Programs\JobBoard\";`, `C:\tools;`, true},
		"with a variable":   {`%JOBBOARD_TEST_LOCAL%\Programs\jobboard;C:\tools`, `C:\tools`, true},
		"not there":         {`C:\tools;;%USERPROFILE%\go\bin;`, `C:\tools;;%USERPROFILE%\go\bin;`, false},
		"a folder below it": {folder + `\plugins`, folder + `\plugins`, false},
		"empty":             {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			for kind, set := range map[uint32]func(registry.Key, string, string) error{
				registry.SZ: registry.Key.SetStringValue, registry.EXPAND_SZ: registry.Key.SetExpandStringValue,
			} {
				key := privateKey(t)
				if err := set(key, valueName, tc.path); err != nil {
					t.Fatal(err)
				}
				removed, err := removeFrom(key, folder)
				if err != nil || removed != tc.removed {
					t.Errorf("removed = %v, %v; want %v", removed, err, tc.removed)
				}
				if got, gotKind, err := key.GetStringValue(valueName); err != nil || got != tc.want || gotKind != kind {
					t.Errorf("the PATH is %q of kind %d, %v; want %q of kind %d", got, gotKind, err, tc.want, kind)
				}
			}
		})
	}
}

func TestRemoveFromAMissingPath(t *testing.T) {
	if removed, err := removeFrom(privateKey(t), folder); removed || err != nil {
		t.Errorf("removed = %v, %v", removed, err)
	}
}

func TestRemoveReportsAPathItCannotRead(t *testing.T) {
	key := privateKey(t)
	if err := key.SetDWordValue(valueName, 1); err != nil {
		t.Fatal(err)
	}
	if removed, err := removeFrom(key, folder); removed || err == nil {
		t.Errorf("removed = %v, %v; want an error", removed, err)
	}
}
