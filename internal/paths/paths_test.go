package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Overrides win; without them the home comes from the user home directory and the state directory
// from the home, never from per-process variables.
func TestResolution(t *testing.T) {
	e := testenv.New(t)

	home, err := Home()
	if err != nil || home != e.CrossPingHome {
		t.Fatalf("Home() = %q, %v; want %q", home, err, e.CrossPingHome)
	}
	state, err := StateDir()
	if err != nil || state != e.StateDir {
		t.Fatalf("StateDir() = %q, %v; want %q", state, err, e.StateDir)
	}

	os.Unsetenv("CROSS_PING_STATE_DIR")
	if state, _ := StateDir(); state != filepath.Join(e.CrossPingHome, "state") {
		t.Errorf("StateDir() without override = %q, want <home>/state", state)
	}

	os.Unsetenv("CROSS_PING_HOME")
	want := filepath.Join(e.Home, ".cross-ping")
	if home, _ := Home(); home != want {
		t.Errorf("Home() without override = %q, want %q", home, want)
	}
	var seen []string
	for _, tmp := range []string{"/var/tmp/a", "/tmp/b"} {
		t.Setenv("TMPDIR", tmp)
		t.Setenv("XDG_RUNTIME_DIR", tmp+"/run")
		state, err := StateDir()
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, state)
	}
	if seen[0] != seen[1] || seen[0] != filepath.Join(want, "state") {
		t.Errorf("state directory depends on TMPDIR or XDG_RUNTIME_DIR: %q", seen)
	}

	t.Setenv("CROSS_PING_STATE_DIR", "relative/state")
	if state, _ := StateDir(); !filepath.IsAbs(state) || !strings.HasSuffix(state, filepath.Join("relative", "state")) {
		t.Errorf("relative override should become absolute: %q", state)
	}
}

func TestPrepare(t *testing.T) {
	e := testenv.New(t)

	fresh := filepath.Join(e.StateDir, "sessions")
	if err := Prepare(fresh); err != nil {
		t.Fatalf("Prepare(new): %v", err)
	}
	info, err := os.Lstat(fresh)
	if err != nil || !info.IsDir() {
		t.Fatalf("new directory missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("new directory mode = %v, want 0700", info.Mode().Perm())
	}
	if err := Prepare(fresh); err != nil {
		t.Errorf("Prepare(existing) = %v", err)
	}

	file := filepath.Join(e.Root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(file); err == nil || !strings.Contains(err.Error(), "isn't a regular directory") {
		t.Errorf("Prepare(file) = %v, want a not-a-directory error", err)
	}

	target := filepath.Join(e.Root, "target")
	link := filepath.Join(e.Root, "link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && (os.IsPermission(err) || errors.Is(err, syscall.Errno(1314))) { // ERROR_PRIVILEGE_NOT_HELD
			t.Skip("creating a symlink requires Windows Developer Mode or privilege; junctions are tested separately")
		}
		t.Fatalf("symlink: %v", err)
	}
	if err := Prepare(link); err == nil || !strings.Contains(err.Error(), "isn't a regular directory") {
		t.Errorf("Prepare(symlink to dir) = %v, want a not-a-directory error", err)
	}
}

func TestPreparePOSIXModesAndOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes and uid ownership")
	}
	e := testenv.New(t)
	wide := filepath.Join(e.Root, "wide")
	if err := os.Mkdir(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(wide); err != nil {
		t.Fatalf("Prepare(0755) = %v", err)
	}
	if info, _ := os.Lstat(wide); info.Mode().Perm() != 0o700 {
		t.Errorf("mode after Prepare = %v, want 0700", info.Mode().Perm())
	}

	if os.Getuid() == 0 {
		t.Skip("running as root: no directory owned by another user is available")
	}
	// The root directory is owned by root; Prepare must refuse it without changing anything.
	if err := Prepare("/"); err == nil || !strings.Contains(err.Error(), "isn't owned by the current user") {
		t.Errorf("Prepare(/) = %v, want a not-owned error", err)
	}
}
