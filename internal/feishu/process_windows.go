package feishu

import (
	"os"
	"os/exec"
	"syscall"
)

const nonblock = 0

// Windows places the private configuration in the user's ACL-protected profile.
func privateConfig(os.FileInfo) bool { return true }
func detach(cmd *exec.Cmd) {
	const detachedProcess = 0x8
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}
