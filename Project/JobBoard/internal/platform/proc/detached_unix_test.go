//go:build linux || darwin

package proc

import (
	"os"

	"golang.org/x/sys/unix"
)

func runningDetached() bool {
	sid, err := unix.Getsid(0)
	return err == nil && sid == os.Getpid()
}
