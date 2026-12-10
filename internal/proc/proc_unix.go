//go:build !windows

package proc

import (
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Alive reports whether pid is a running process: kill(pid, 0) succeeds or is refused with EPERM.
func Alive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// CodexInDir looks for an executable codex in a single PATH entry.
func CodexInDir(dir string) string {
	if dir == "" {
		return ""
	}
	path := filepath.Join(dir, "codex")
	// LookPath must check this directory even when dir is ".".
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if _, err := exec.LookPath(abs); err != nil {
		return ""
	}
	return path
}

// POSIX host walks historically skip processes with unreadable arguments.
func hostArguments(pid int) ([]string, bool) {
	argv, _ := Arguments(pid)
	return argv, true
}
