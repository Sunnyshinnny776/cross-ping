//go:build !crossping_test

package hook

import "time"

// spawnedOverride is disabled in release builds.
func spawnedOverride() (time.Time, bool) { return time.Time{}, false }
