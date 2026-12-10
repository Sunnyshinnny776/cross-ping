package attach

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestStorageUsageSkipsJunction(t *testing.T) {
	e := testenv.New(t)
	root, err := openDirs(e.StateDir, true, "attachments")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	target := filepath.Join(e.Root, "target")
	if err := os.MkdirAll(filepath.Join(target, "0"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "0", "external"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/d", "/c", "mklink", "/J", "mredirect", target)
	cmd.Dir = root.Name()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
	u, err := StorageUsage()
	if err != nil || u != (Usage{}) {
		t.Fatalf("junction usage = %+v, %v", u, err)
	}
}
