package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// On darwin: a terminal device number maps to its /dev name.
func TestDeviceName(t *testing.T) {
	matches, _ := filepath.Glob("/dev/ttys[0-9][0-9][0-9]")
	if len(matches) == 0 {
		t.Skip("no /dev/ttysNNN pseudo-terminal exists on this machine to check name lookup")
	}
	var stat unix.Stat_t
	if err := unix.Stat(matches[0], &stat); err != nil {
		t.Fatal(err)
	}
	if got := deviceName(uint64(uint32(stat.Rdev))); got != filepath.Base(matches[0]) || !strings.HasPrefix(got, "tty") {
		t.Errorf("deviceName(%s) = %q", matches[0], got)
	}
}

// The kernel's executable path decides the desktop app host. A /bin/sleep started through a link
// placed where the app keeps its agent host shows that path in argv[0] but is no app host.
func TestAppHostUsesKernelPath(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self, _ = filepath.EvalSymlinks(self)
	if got, ok := executablePath(os.Getpid()); !ok || got != self {
		t.Errorf("executablePath(self) = %q, %v; want %q", got, ok, self)
	}
	if _, ok := executablePath(0); ok {
		t.Error("PID 0 has no executable path")
	}

	bin := filepath.Join(t.TempDir(), "Antigravity.app", "Contents", "Resources", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(bin, "language_server")
	if err := os.Symlink("/bin/sleep", link); err != nil {
		t.Fatal(err)
	}
	sleep := exec.Command(link, "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sleep.Process.Kill(); sleep.Wait() })
	pid := sleep.Process.Pid
	if argv, ok := Arguments(pid); !ok || argv[0] != link {
		t.Fatalf("Arguments = %q, %v; want argv[0] %q", argv, ok, link)
	}
	target, _ := filepath.EvalSymlinks(link)
	if got, ok := executablePath(pid); !ok || got != target {
		t.Errorf("executablePath = %q, %v; want %q", got, ok, target)
	}
	if AppHost(pid) {
		t.Error("a process is an app host by its kernel executable path, not by argv[0]")
	}
	if provider, host, ok := findHost(pid, parent, hostArguments, AppHost); ok && host == pid {
		t.Errorf("findHost from the link = %s, %d; the link itself must not be a host", provider, host)
	}
}
