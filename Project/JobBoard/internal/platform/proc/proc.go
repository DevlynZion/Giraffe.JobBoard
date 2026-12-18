package proc

import (
	"errors"
	"os"
	"os/exec"
	"time"
)

const StartTimeTolerance = time.Second

var ErrNotRunning = errors.New("process is not running")

func Alive(pid int, startTime time.Time) bool {
	if pid <= 0 {
		return false
	}
	actual, err := StartTime(pid)
	if err != nil {
		return false
	}
	diff := actual.Sub(startTime)
	if diff < 0 {
		diff = -diff
	}
	return diff <= StartTimeTolerance
}

func Parent() int {
	return os.Getppid()
}

func SpawnDetached(exe string, args []string, env []string) (int, error) {
	cmd, err := startDetached(exe, args, env)
	if err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return pid, err
	}
	return pid, nil
}

func newDetachedCommand(exe string, args []string, env []string) *exec.Cmd {
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Dir = os.TempDir()
	return cmd
}
