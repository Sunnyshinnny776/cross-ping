package store

import (
	"io/fs"
	"testing"

	"golang.org/x/sys/windows"
)

// Only a sharing violation counts as a replacement collision; access denied and a missing file
// remain their own errors.
func TestReplacementCollision(t *testing.T) {
	if !replacementCollision(&fs.PathError{Op: "open", Path: "x", Err: windows.ERROR_SHARING_VIOLATION}) {
		t.Error("a sharing violation is not a collision")
	}
	for _, errno := range []windows.Errno{windows.ERROR_ACCESS_DENIED, windows.ERROR_LOCK_VIOLATION, windows.ERROR_FILE_NOT_FOUND} {
		if replacementCollision(&fs.PathError{Op: "open", Path: "x", Err: errno}) {
			t.Errorf("%v counts as a collision", errno)
		}
	}
}
