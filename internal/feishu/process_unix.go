//go:build !windows

package feishu

import (
	"os"
	"os/exec"
	"syscall"
)

const nonblock = syscall.O_NONBLOCK

func privateConfig(st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && sys.Uid == uint32(os.Getuid()) && st.Mode().Perm() == 0600
}

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
