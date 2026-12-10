package proc

import (
	"bytes"
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWindowsCurrentProcess(t *testing.T) {
	pid := os.Getpid()
	if !Alive(pid) || Alive(0) || Alive(-1) {
		t.Fatal("incorrect liveness for current or invalid process")
	}
	if p, ok := parent(pid); !ok || p != os.Getppid() {
		t.Fatalf("parent = %d, %v; want %d", p, ok, os.Getppid())
	}
	argv, ok := Arguments(pid)
	if !ok || len(argv) == 0 || !slices.Equal(argv[1:], os.Args[1:]) {
		t.Fatalf("argument boundaries differ: got %q, want %q", argv, os.Args)
	}
	image, err := os.Stat(argv[0])
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Stat(exe)
	if err != nil || !os.SameFile(image, self) {
		t.Fatal("first argument does not identify the current image")
	}
	// The image path, which is no desktop app agent host.
	if path, ok := executablePath(pid); !ok || path != argv[0] || AppHost(pid) {
		t.Fatalf("executablePath = %q, %v, AppHost = %v; want %q, not an app host", path, ok, AppHost(pid), argv[0])
	}
	boot, err := BootTime()
	born, ok := StartTime(pid)
	if err != nil || !ok || boot <= 0 || born < boot-2000 || born > time.Now().UnixMilli()+2000 {
		t.Fatalf("boot = %d, process start = %d (ok=%v, err=%v)", boot, born, ok, err)
	}
}

// Use the already-running test binary as an ordinary child; no host fixture is built.
func TestWindowsChildProcess(t *testing.T) {
	const marker = "CROSS_PING_TEST_PROC_CHILD"
	if os.Getenv(marker) == "1" {
		_, err := io.Copy(io.Discard, os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestWindowsChildProcess$", "--", "a b", "", "原始参数"}
	child := exec.Command(exe, args...)
	child.Env = append(os.Environ(), marker+"=1")
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	}()
	pid := child.Process.Pid
	if p, ok := parent(pid); !ok || p != os.Getpid() {
		t.Fatalf("child parent = %d, %v, want %d", p, ok, os.Getpid())
	}
	argv, ok := Arguments(pid)
	if !ok || len(argv) == 0 || !slices.Equal(argv[1:], args) {
		t.Fatalf("child argv = %q, want arguments %q", argv, args)
	}
	in.Close()
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if Alive(pid) {
		t.Fatalf("exited child %d reported as alive", pid)
	}
}

func TestWindowsHostArgumentFallback(t *testing.T) {
	for _, tc := range []struct {
		image          string
		complete, want bool
	}{
		{"codex.exe", false, true},
		{"pwsh.exe", false, true},
		{"NODE.exe", false, false},
		{"node.exe", true, true},
	} {
		if got := canIdentifyImage([]string{tc.image}, tc.complete); got != tc.want {
			t.Errorf("%s, complete=%v: got %v", tc.image, tc.complete, got)
		}
	}
	if canIdentifyImage(nil, false) {
		t.Fatal("accepted an unreadable image")
	}
}

// Keep the launcher's kernel object available after it exits. Its PID must
// still be rejected even though OpenProcess can open the retained object.
func TestWindowsExitedLauncher(t *testing.T) {
	const role = "CROSS_PING_TEST_WINDOWS_PROCESS_ROLE"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	newProcess := func(value string) *exec.Cmd {
		cmd := exec.Command(exe, "-test.run=^TestWindowsExitedLauncher$")
		cmd.Env = append(os.Environ(), role+"="+value)
		return cmd
	}
	switch os.Getenv(role) {
	case "leaf":
		time.Sleep(45 * time.Second)
		return
	case "launcher":
		leaf := newProcess("leaf")
		if err := leaf.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Println(leaf.Process.Pid)
		io.Copy(io.Discard, os.Stdin)
		os.Exit(259)
	}
	launcher := newProcess("launcher")
	var output bytes.Buffer
	launcher.Stdout = &output
	input, err := launcher.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	pid := launcher.Process.Pid
	h, err := openProcess(pid, windows.SYNCHRONIZE)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	input.Close()
	if err := launcher.Wait(); err == nil || launcher.ProcessState.ExitCode() != 259 {
		t.Fatalf("launcher exit: %v", err)
	}
	leafPID, err := strconv.Atoi(strings.TrimSpace(output.String()))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := os.FindProcess(leafPID)
	if err != nil {
		t.Fatal(err)
	}
	defer leaf.Release()
	defer leaf.Kill()
	if !Alive(leafPID) || Alive(pid) {
		t.Fatal("incorrect liveness after launcher exit")
	}
	if _, ok := hostArguments(pid); ok {
		t.Fatal("accepted exited launcher as a host candidate")
	}
	if p, ok := parent(leafPID); ok {
		t.Fatalf("accepted exited launcher %d", p)
	}
}
