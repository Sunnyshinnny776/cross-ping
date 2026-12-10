//go:build !windows

package store

import (
	"os"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// A home pre-created with a wider mode is narrowed to 0700 when cross-ping uses it.
func TestPrecreatedHome(t *testing.T) {
	e := testenv.New(t)
	if err := os.MkdirAll(e.CrossPingHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.CrossPingHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabled(true, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(e.CrossPingHome); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("home mode = %v, %v; want 0700", info.Mode().Perm(), err)
	}
}
