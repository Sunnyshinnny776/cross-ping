package core

import (
	"path/filepath"
	"testing"
)

// Walking ".." at a volume root must stay there. Neither case requires
// access to a second drive or a network share.
func TestReservationVolumeRoots(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`c:\`, "C:/"},
		{`c:\..\..`, "C:/"},
		{`\\host\share`, "//host/share/"},
		{`\\host\share\..\..`, "//host/share/"},
	} {
		if got := canonicalPath(tc.raw); got != tc.want {
			t.Errorf("canonicalPath(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	root := t.TempDir()
	drive := `C:\`
	if filepath.VolumeName(root) == "C:" {
		drive = `D:\`
	}
	if got, ok := NormalizePattern(root, root, drive); ok {
		t.Errorf("accepted other drive root %q as %q", drive, got)
	}
	if got, ok := NormalizePattern(`\\host\share`, `\\host\share`, `\\host\share-other`); ok {
		t.Errorf("accepted other share root as %q", got)
	}
}
