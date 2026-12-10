//go:build darwin || linux

package attach

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
	"golang.org/x/sys/unix"
)

func TestStorageUsageSkipsLinksAndSpecialFiles(t *testing.T) {
	e := testenv.New(t)
	dir := filepath.Join(e.StateDir, "attachments")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	external := t.TempDir()
	data := filepath.Join(external, "source")
	if err := os.WriteFile(data, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(dir, "mredirect")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"mlink", "mhard", "mfifo"} {
		slot := filepath.Join(dir, id, "0")
		if err := os.MkdirAll(slot, 0700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(slot, "note")
		var err error
		switch id {
		case "mlink":
			err = os.Symlink(data, p)
		case "mhard":
			err = os.Link(data, p)
		case "mfifo":
			err = unix.Mkfifo(p, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := StorageUsage()
	if got != (Usage{}) || err != nil {
		t.Fatalf("special file usage = %+v, %v", got, err)
	}
}

func TestStorageUsageDoesNotRepairPermissions(t *testing.T) {
	e := testenv.New(t)
	if err := os.Mkdir(e.CrossPingHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.CrossPingHome, 0755); err != nil {
		t.Fatal(err)
	}
	if u, err := StorageUsage(); err == nil || u != (Usage{}) {
		t.Fatalf("unverified usage = %+v, %v", u, err)
	}
	fi, err := os.Stat(e.CrossPingHome)
	if err != nil || fi.Mode().Perm() != 0755 {
		t.Fatalf("permissions changed: %v, %v", fi, err)
	}
}
