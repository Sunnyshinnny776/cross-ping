//go:build !darwin && !windows

package proc

// executablePath is not probed here: the Antigravity desktop app runs on macOS and Windows only.
func executablePath(pid int) (string, bool) { return "", false }
