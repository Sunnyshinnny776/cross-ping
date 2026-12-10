package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Windows stand-ins: a provider host is a hard link to this test binary that only sleeps, keeps
// running until killed and is named after the provider; Sleeper with "0" exits at once.
func TestWindowsHostsAndSleeper(t *testing.T) {
	e := New(t)
	started := StartHost(t, e, "codex")
	if filepath.Base(started.Path) != "codex.exe" {
		t.Errorf("StartHost ran %q", started.Path)
	}
	exe, _ := os.Executable()
	self, _ := os.Stat(exe)
	linked, err := os.Stat(started.Path)
	if err != nil || !os.SameFile(self, linked) {
		t.Errorf("the host is not a link to the test binary: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- started.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the host exited early: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	started.Process.Kill()
	<-done

	start := time.Now()
	if err := exec.Command(Sleeper(t), "0").Run(); err != nil || time.Since(start) > 5*time.Second {
		t.Errorf("Sleeper 0 = %v after %v", err, time.Since(start))
	}
}
