package userpath

import (
	"errors"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	valueName        = "Path"
	hwndBroadcast    = 0xffff
	wmSettingChange  = 0x001a
	smtoAbortIfHung  = 0x0002
	broadcastTimeout = 1000
)

func Remove(folder string) (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	removed, err := removeFrom(key, folder)
	if err = errors.Join(err, key.Close()); removed {
		announce()
	}
	return removed, err
}

func removeFrom(key registry.Key, folder string) (bool, error) {
	path, kind, err := key.GetStringValue(valueName)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	entries := strings.Split(path, ";")
	kept := slices.DeleteFunc(slices.Clone(entries), func(entry string) bool { return names(entry, folder) })
	if len(kept) == len(entries) {
		return false, nil
	}
	set := key.SetStringValue
	if kind == registry.EXPAND_SZ {
		set = key.SetExpandStringValue
	}
	if err := set(valueName, strings.Join(kept, ";")); err != nil {
		return false, err
	}
	return true, nil
}

func names(entry, folder string) bool {
	expanded, err := registry.ExpandString(entry)
	if err != nil {
		expanded = entry
	}
	return strings.EqualFold(strings.TrimRight(strings.Trim(strings.TrimSpace(expanded), `"`), `\`), folder)
}

func announce() {
	area, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(
		hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(area)), smtoAbortIfHung, broadcastTimeout, 0)
}
