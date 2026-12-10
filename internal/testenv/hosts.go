package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Tests never build or copy executables: a provider host is a symbolic link named after the
// provider that points at a system binary, and failure injection uses a short sh script. On Linux
// it points at the running test binary instead: the sleep of Ubuntu 26.04 and other uutils systems
// refuses to run under another name. On Windows a host is a hard link to the test binary named
// <provider>.exe, so that the image path carries the provider name. No bytes are copied, and the
// test binary started under such a name only sleeps (sleeper.go). ShellHost and Script remain
// POSIX only.

// Host creates, in dir (a fresh directory of t when dir is ""), a symbolic link named provider that
// points at a program that sleeps, and returns its path. Started with an argument such as "600" it sleeps; its
// argv[0] is the returned path, so process detection sees the provider name.
func Host(t testing.TB, dir, provider string) string {
	t.Helper()
	return link(t, dir, provider, "/bin/sleep")
}

// ShellHost is Host pointing at /bin/sh, for tests that need arbitrary arguments in the host's
// argument vector: start it as `<path> -c 'sleep 600; :' <more arguments>`.
func ShellHost(t testing.TB, dir, provider string) string {
	t.Helper()
	return link(t, dir, provider, "/bin/sh")
}

// Sleeper returns a program that is no provider host, started like Host with a number of seconds
// to sleep ("0" exits at once): /bin/sleep on POSIX, a sleep.exe link on Windows.
func Sleeper(t testing.TB) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return "/bin/sleep"
	}
	return link(t, "", "sleep", "/bin/sleep")
}

func link(t testing.TB, dir, name, target string) string {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	if runtime.GOOS == "windows" {
		if target != "/bin/sleep" {
			t.Fatalf("testenv: %s stand-ins are POSIX only", target)
		}
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("testenv: %v", err)
		}
		path := filepath.Join(dir, name+".exe")
		if err := os.Link(exe, path); err != nil {
			t.Fatalf("testenv: linking the test binary as %s (same NTFS volume needed): %v", name, err)
		}
		return path
	}
	if runtime.GOOS == "linux" && target == "/bin/sleep" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("testenv: %v", err)
		}
		target = exe
	}
	path := filepath.Join(dir, name)
	if err := os.Symlink(target, path); err != nil {
		t.Fatalf("testenv: %v", err)
	}
	return path
}

// StartHost starts a Host for provider in its own session (no controlling terminal) with the
// environment of e and returns it; it is killed when t ends. Poll with Eventually before relying
// on its arguments being readable.
func StartHost(t testing.TB, e *Env, provider string) *exec.Cmd {
	t.Helper()
	command := exec.Command(Host(t, "", provider), "600")
	command.Env = e.Environ()
	detach(command)
	if err := command.Start(); err != nil {
		t.Fatalf("testenv: starting a %s host: %v", provider, err)
	}
	t.Cleanup(func() {
		command.Process.Kill()
		command.Wait()
	})
	return command
}

// Script writes an executable sh script named name into dir (a fresh directory of t when dir is "")
// and returns its path. body follows the "#!/bin/sh" line.
func Script(t testing.TB, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Fatalf("testenv: sh scripts are POSIX only")
	}
	if dir == "" {
		dir = t.TempDir()
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("testenv: %v", err)
	}
	return path
}

// Eventually polls check every 10 ms until it returns true or timeout passes.
func Eventually(timeout time.Duration, check func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if check() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
