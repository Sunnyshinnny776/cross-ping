//go:build windows

package testenv

import "os/exec"

// detach is a no-op: Windows has no controlling terminal.
func detach(command *exec.Cmd) {}
