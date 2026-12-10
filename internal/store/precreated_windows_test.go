package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// A home pre-created with an ACL that grants others access is refused, not repaired, by the options
// and by private initialization of a lock directory below it; the same home created by private
// initialization works. TryFileLock itself only needs an existing directory.
func TestPrecreatedHome(t *testing.T) {
	e := testenv.New(t)
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(e.CrossPingHome)
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); err != nil {
		t.Fatal(err)
	}
	private := func(err error) bool { return err != nil && strings.Contains(err.Error(), "private user ACL") }
	if err := SetEnabled(true, DefaultOptions()); !private(err) {
		t.Errorf("SetEnabled on a shared home = %v", err)
	}
	slack := filepath.Join(e.CrossPingHome, "var", "slack")
	if err := paths.Prepare(slack); !private(err) {
		t.Errorf("Prepare under a shared home = %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.CrossPingHome, "var")); !os.IsNotExist(err) {
		t.Errorf("a refused home gained a subdirectory: %v", err)
	}

	if err := os.Remove(e.CrossPingHome); err != nil {
		t.Fatal(err)
	}
	if err := paths.Prepare(e.CrossPingHome); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabled(true, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	if err := paths.Prepare(slack); err != nil {
		t.Fatal(err)
	}
	lock, ok, err := TryFileLock(filepath.Join(slack, "adapter.lock"))
	if err != nil || !ok {
		t.Fatalf("TryFileLock under a private home = %v, %v", ok, err)
	}
	lock.Release()
}
