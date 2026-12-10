//go:build darwin || linux

package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// startHost starts a host link at path (testenv.Host or ShellHost), in its own session (no
// controlling terminal), and returns it once its arguments are readable.
func startHost(t *testing.T, e *testenv.Env, path string, args ...string) *exec.Cmd {
	t.Helper()
	command := exec.Command(path, args...)
	command.Env = e.Environ()
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { command.Process.Kill(); command.Wait() })
	for attempt := 0; attempt < 100; attempt++ {
		if argv, ok := Arguments(command.Process.Pid); ok && len(argv) > 0 && argv[0] == path {
			return command
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("arguments of %s never became readable", path)
	return nil
}

// Argument boundaries survive spaces in the executable path.
func TestArgumentsKeepBoundaries(t *testing.T) {
	e := testenv.New(t)
	dir := filepath.Join(e.Root, "Application Support", "Claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A /bin/sh link keeps arbitrary arguments; ": " stops sh from exec'ing sleep in its place.
	claude := testenv.ShellHost(t, dir, "claude")
	host := startHost(t, e, claude, "-c", "sleep 600; :", "two words")
	argv, ok := Arguments(host.Process.Pid)
	if !ok || !reflect.DeepEqual(argv, []string{claude, "-c", "sleep 600; :", "two words"}) {
		t.Fatalf("Arguments = %q, %v", argv, ok)
	}
	if !MatchesProvider(ProviderClaude, argv) {
		t.Error("a claude path with spaces should match")
	}
	if _, ok := Arguments(0); ok {
		t.Error("Arguments(0) should fail")
	}
}

// With real processes: a host is the process itself when it matches.
func TestFindHostRealProcess(t *testing.T) {
	e := testenv.New(t)
	codex := testenv.Host(t, "", "codex")
	host := startHost(t, e, codex, "600")
	if provider, pid, ok := FindHost(host.Process.Pid); !ok || provider != ProviderCodex || pid != host.Process.Pid {
		t.Errorf("FindHost(fake codex) = %s, %d, %v", provider, pid, ok)
	}
	if parentPID, ok := parent(host.Process.Pid); !ok || parentPID != os.Getpid() {
		t.Errorf("parent(fake codex) = %d, %v; want %d", parentPID, ok, os.Getpid())
	}
}

// A process without a controlling terminal has none; name lookup is platform-specific.
func TestTty(t *testing.T) {
	e := testenv.New(t)
	host := startHost(t, e, testenv.Host(t, "", "claude"), "600")
	if name := Tty(host.Process.Pid); name != "" {
		t.Errorf("a process without a controlling terminal has tty %q", name)
	}
	if Tty(1) != "" || Tty(0) != "" {
		t.Error("PID 1 and below have no tty")
	}
}

func TestStartAndBootTime(t *testing.T) {
	e := testenv.New(t)
	before := time.Now().UnixMilli()
	host := startHost(t, e, testenv.Host(t, "", "agy"), "600")
	after := time.Now().UnixMilli()
	start, ok := StartTime(host.Process.Pid)
	if !ok || start < before-2000 || start > after+2000 { // within the 2 s tolerance of host checks
		t.Errorf("StartTime = %d, %v; want within [%d, %d]", start, ok, before, after)
	}
	if again, _ := StartTime(host.Process.Pid); again != start {
		t.Errorf("StartTime changed: %d then %d", start, again)
	}
	host.Process.Kill()
	host.Wait()
	if _, ok := StartTime(host.Process.Pid); ok {
		t.Error("StartTime of an exited process should fail")
	}
	boot, err := BootTime()
	now := time.Now().UnixMilli()
	if err != nil || boot <= 0 || boot > now || boot < now-400*24*3600*1000 {
		t.Errorf("BootTime = %d, %v", boot, err)
	}
	if own, ok := StartTime(os.Getpid()); !ok || own < boot {
		t.Errorf("own start %d before boot %d", own, boot)
	}
}
