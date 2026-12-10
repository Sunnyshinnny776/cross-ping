//go:build crossping_test

package hook

import (
	"os"
	"strconv"
	"time"
)

// spawnedOverride: tests run the hook inside the test process, whose parent is the test runner,
// so the hook counts as started now unless CROSS_PING_HOOK_SPAWNED_MS gives another time.
func spawnedOverride() (time.Time, bool) {
	if ms, err := strconv.ParseInt(os.Getenv("CROSS_PING_HOOK_SPAWNED_MS"), 10, 64); err == nil {
		return time.UnixMilli(ms), true
	}
	return time.Now(), true
}
