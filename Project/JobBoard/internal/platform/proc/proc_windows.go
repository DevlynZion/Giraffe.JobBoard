package proc

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const detachedFlags = windows.CREATE_NO_WINDOW | windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP

func StartTime(pid int) (time.Time, error) {
	if pid <= 0 || pid > int(^uint32(0)) {
		return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
		}
		return time.Time{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	event, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return time.Time{}, fmt.Errorf("wait for process %d: %w", pid, err)
	}
	if event != uint32(windows.WAIT_TIMEOUT) {
		return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Time{}, fmt.Errorf("process times of %d: %w", pid, err)
	}
	return time.Unix(0, creation.Nanoseconds()), nil
}

func startDetached(exe string, args []string, env []string) (*exec.Cmd, error) {
	cmd := newDetachedCommand(exe, args, env)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: detachedFlags | windows.CREATE_BREAKAWAY_FROM_JOB,
	}
	err := cmd.Start()
	if err == nil {
		return cmd, nil
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, err
	}
	cmd = newDetachedCommand(exe, args, env)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: detachedFlags,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
