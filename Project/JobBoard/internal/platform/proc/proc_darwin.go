package proc

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

const zombieState = 5

func StartTime(pid int) (time.Time, error) {
	if pid <= 0 {
		return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(err, unix.EIO) || errors.Is(err, unix.ESRCH) {
			return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
		}
		return time.Time{}, fmt.Errorf("sysctl kern.proc.pid %d: %w", pid, err)
	}
	if int(info.Proc.P_pid) != pid || info.Proc.P_stat == zombieState {
		return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
	}
	started := info.Proc.P_starttime
	return time.Unix(started.Sec, int64(started.Usec)*int64(time.Microsecond)), nil
}
