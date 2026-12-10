//go:build !windows

package proc

import (
	"os"
	"os/exec"
	"testing"
)

func TestAlive(t *testing.T) {
	if !Alive(os.Getpid()) {
		t.Error("the test process should be alive")
	}
	if Alive(1) || Alive(0) || Alive(-5) {
		t.Error("PID 1 and below are never alive")
	}
	child := exec.Command("/bin/sh", "-c", "exit 0")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	if Alive(child.Process.Pid) {
		t.Errorf("exited child %d reported alive", child.Process.Pid)
	}
}
