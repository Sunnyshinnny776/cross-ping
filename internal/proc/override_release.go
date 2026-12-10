//go:build !crossping_test

package proc

// hostOverride is disabled in release builds: CROSS_PING_AGENT could impersonate any host.
func hostOverride() (string, int, bool) { return "", 0, false }
