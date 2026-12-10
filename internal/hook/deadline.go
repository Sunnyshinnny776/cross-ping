package hook

import (
	"os"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
)

const (
	// outputMargin leaves time for the response to reach the host and for this process to exit
	// before the host's hook timeout.
	outputMargin = 3 * time.Second
	// launcherWindow bounds how long before this process a parent may have started and still be
	// the shell the host started for this hook (PowerShell for Codex on Windows, sh elsewhere). An
	// older parent is a long-lived process, so this process's own start is used instead.
	launcherWindow = time.Minute
)

// outputDeadline is the latest time a hook may still write messages it claimed: the host
// discards a response after its timeout, so a claim confirmed later would be lost. The
// timeout is the one written for this hook in h, else setup.HookTimeout.
func outputDeadline(host int, h setup.Home, event string) time.Time {
	timeout, ok := setup.WrittenHookTimeout(h, event)
	if !ok {
		timeout = setup.HookTimeout
	}
	return spawnedAt(host).Add(timeout - outputMargin)
}

// spawnedAt estimates when the host started this hook command.
func spawnedAt(host int) time.Time {
	if t, ok := spawnedOverride(); ok {
		return t
	}
	self, ok := proc.StartTime(os.Getpid())
	if !ok {
		return time.Now()
	}
	var parent int64
	launcher := false
	if pid := os.Getppid(); pid != host {
		parent, launcher = proc.StartTime(pid)
	}
	return time.UnixMilli(launchedAt(self, parent, launcher))
}

// launchedAt picks the start of the launcher shell, when this process has one that started shortly
// before it, else this process's own start (milliseconds since the epoch).
func launchedAt(self, parent int64, launcher bool) int64 {
	if launcher && parent <= self && self-parent <= launcherWindow.Milliseconds() {
		return parent
	}
	return self
}
