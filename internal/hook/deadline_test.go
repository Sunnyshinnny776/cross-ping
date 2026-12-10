package hook

import (
	"testing"
	"time"
)

func TestLaunchedAt(t *testing.T) {
	const self = int64(1_000_000)
	for _, tc := range []struct {
		name     string
		parent   int64
		launcher bool
		want     int64
	}{
		{"host is the parent", self - 5000, false, self},
		{"slow launcher shell", self - 8000, true, self - 8000},
		{"long-lived parent", self - 61_000, true, self},
		{"reused parent pid", self + 10, true, self},
	} {
		if got := launchedAt(self, tc.parent, tc.launcher); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

// The watcher stays for almost a day of idling and still exits before the enforced timeout.
func TestWatchLimit(t *testing.T) {
	if watchLimit != 86100*time.Second {
		t.Fatal(watchLimit)
	}
}
