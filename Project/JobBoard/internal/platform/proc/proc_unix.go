//go:build linux || darwin

package proc

import (
	"os/exec"
	"syscall"
)

func startDetached(exe string, args []string, env []string) (*exec.Cmd, error) {
	cmd := newDetachedCommand(exe, args, env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
