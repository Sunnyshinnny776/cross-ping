//go:build !windows

package core

import (
	"os"

	"golang.org/x/sys/unix"
)

// A substituted FIFO must not block the maintenance worker before its Stat check.
func openMaintenanceState(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}
