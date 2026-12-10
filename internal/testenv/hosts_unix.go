//go:build !windows

package testenv

import (
	"os/exec"
	"syscall"
)

// detach starts command in its own session, without a controlling terminal.
func detach(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
