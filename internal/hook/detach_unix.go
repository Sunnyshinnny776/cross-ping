//go:build !windows

package hook

import (
	"os/exec"
	"syscall"
)

func detachIdle(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
