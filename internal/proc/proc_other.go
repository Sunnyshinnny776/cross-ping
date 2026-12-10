//go:build !darwin && !linux && !windows

package proc

import "errors"

var errNotYet = errors.New("process probing is not implemented on this platform yet")

func parent(pid int) (int, bool) { return 0, false }

// Arguments returns the argument vector of pid; not available on this platform yet.
func Arguments(pid int) (argv []string, ok bool) { return nil, false }

func tty(pid int) string { return "" }

// StartTime returns the start time of pid; not available on this platform yet.
func StartTime(pid int) (ms int64, ok bool) { return 0, false }

// BootTime returns the system boot time; not available on this platform yet.
func BootTime() (int64, error) { return 0, errNotYet }
