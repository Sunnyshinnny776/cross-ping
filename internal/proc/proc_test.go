package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestMatchesProvider(t *testing.T) {
	cases := []struct {
		provider string
		argv     []string
		want     bool
	}{
		{ProviderClaude, []string{"/Users/x/Library/Application Support/Claude/claude-code/1.0/claude", "--resume"}, true},
		{ProviderClaude, []string{"node", "/opt/my tools/node_modules/@anthropic-ai/claude-code/cli.js"}, true},
		{ProviderClaude, []string{"/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, true},
		{ProviderClaude, []string{"/usr/bin/tmux", "new-session", "claude"}, false},
		{ProviderClaude, []string{`C:\Users\x\AppData\Local\claude.exe`}, true},
		{ProviderClaude, []string{`C:\nodejs\node.exe`, `C:\npm\node_modules\@anthropic-ai\claude-code\cli.js`}, true},
		{ProviderClaude, []string{"claudette"}, false},
		{ProviderClaude, []string{`C:\Users\x\AppData\Roaming\npm\node_modules\@anthropic-ai\claude-code\bin\claude.exe`}, true},
		{ProviderCodex, []string{"/opt/homebrew/bin/codex", "app-server"}, true},
		{ProviderCodex, []string{"/x/lib/node_modules/@openai/codex/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/codex/codex-native"}, true},
		{ProviderCodex, []string{"/usr/bin/env", "codex"}, false},
		{ProviderCodex, []string{`C:\tools\CODEX.EXE`}, false}, // base names are case-sensitive
		{ProviderCodex, []string{`C:\tools\codex.exe`}, true},
		{ProviderCodex, []string{`C:\Users\x\AppData\Roaming\npm\node_modules\@openai\codex\node_modules\@openai\codex-win32-x64\vendor\x86_64-pc-windows-msvc\codex\codex.exe`}, true},
		{ProviderCodex, []string{`C:\Program Files\nodejs\node.exe`, `C:\Users\x\AppData\Roaming\npm\node_modules\@openai\codex\bin\codex.js`}, false},
		{ProviderAgy, []string{"/usr/local/bin/agy"}, true},
		{ProviderAgy, []string{`C:\Users\x\AppData\Local\Programs\agy\agy.exe`}, true},
		{ProviderAgy, []string{"/usr/local/bin/antigravity"}, false},
		{ProviderClaude, nil, false},
		{"gemini", []string{"gemini"}, false},
	}
	for _, c := range cases {
		if got := MatchesProvider(c.provider, c.argv); got != c.want {
			t.Errorf("MatchesProvider(%s, %q) = %v, want %v", c.provider, c.argv, got, c.want)
		}
	}
	testenv.New(t)
	t.Setenv("CROSS_PING_AGY_BIN", "/opt/agy/bin/agy-real")
	if !MatchesProvider(ProviderAgy, []string{"/somewhere/agy-real"}) {
		t.Error("the base name of CROSS_PING_AGY_BIN should match agy")
	}
}

// The walk starts with the process itself, returns the nearest provider and stops after 12
// processes or at PID 1.
func TestFindHostWalk(t *testing.T) {
	// 100 (shell) → 90 (codex) → 80 (bash) → 70 (claude) → 1
	parents := map[int]int{100: 90, 90: 80, 80: 70, 70: 1}
	argv := map[int][]string{
		100: {"/bin/zsh"}, 90: {"/opt/bin/codex"}, 80: {"/bin/bash"}, 70: {"/usr/local/bin/claude"},
	}
	parentOf := func(pid int) (int, bool) { next, ok := parents[pid]; return next, ok }
	argsOf := func(pid int) ([]string, bool) { a, ok := argv[pid]; return a, ok }

	if provider, pid, ok := findHost(100, parentOf, argsOf, noApp); !ok || provider != ProviderCodex || pid != 90 {
		t.Errorf("findHost(100) = %s, %d, %v; want the nearer codex 90", provider, pid, ok)
	}
	if provider, pid, ok := findHost(70, parentOf, argsOf, noApp); !ok || provider != ProviderClaude || pid != 70 {
		t.Errorf("findHost(70) = %s, %d, %v; want the process itself", provider, pid, ok)
	}
	if _, _, ok := findHost(1, parentOf, argsOf, noApp); ok {
		t.Error("PID 1 is never a host")
	}
	// A chain longer than 12 processes is not searched to the end.
	long := map[int]int{}
	longArgs := map[int][]string{}
	for pid := 200; pid > 185; pid-- {
		long[pid] = pid - 1
		longArgs[pid] = []string{"/bin/sh"}
	}
	longArgs[186] = []string{"/usr/bin/claude"} // the 15th process
	if _, _, ok := findHost(200, func(p int) (int, bool) { n, ok := long[p]; return n, ok },
		func(p int) ([]string, bool) { a, ok := longArgs[p]; return a, ok }, noApp); ok {
		t.Error("a host beyond 12 processes must not be found")
	}
	// An unreadable parent ends the walk.
	if _, _, ok := findHost(55, parentOf, argsOf, noApp); ok {
		t.Error("an unknown process has no host")
	}
}

// A validated child-to-host edge remains usable when the host's launcher exits.
func TestFindHostAfterLauncherExit(t *testing.T) {
	parentOf := func(pid int) (int, bool) { return 20, pid == 10 }
	argsOf := func(pid int) ([]string, bool) {
		if pid == 20 {
			return []string{"codex.exe"}, true
		}
		return []string{"pwsh.exe"}, true
	}
	name, pid, ok := findHost(10, parentOf, argsOf, noApp)
	if !ok || name != ProviderCodex || pid != 20 {
		t.Fatalf("got %q, %d, %v; want codex, 20, true", name, pid, ok)
	}
	if _, _, ok := findHost(11, parentOf, argsOf, noApp); ok {
		t.Fatal("crossed an unverified parent edge")
	}
}

func TestFindHostStopsAtAmbiguousWrapper(t *testing.T) {
	parentOf := func(pid int) (int, bool) { return pid - 1, true }
	argsOf := func(pid int) ([]string, bool) {
		switch pid {
		case 12:
			return []string{"pwsh.exe"}, true
		case 11:
			return []string{"node.exe"}, false
		default:
			return []string{"codex.exe"}, true
		}
	}
	if _, _, ok := findHost(12, parentOf, argsOf, noApp); ok {
		t.Fatal("assigned the session to the outer host across an ambiguous wrapper")
	}
}

func noApp(int) bool { return false }

// A Codex app-server started by the app-server daemon's supervisor is replaced on every update, so
// its supervisor stands for the host; any other codex host is itself.
func TestFindHostCodexDaemon(t *testing.T) {
	daemon := "/Users/x/.codex/packages/app-server-daemon/releases/0.175.0-aarch64-apple-darwin/bin/codex"
	// 100 (cross-ping mcp) → 90 (app-server) → 80 (supervisor) → 1
	// 60 (cross-ping mcp) → 50 (app-server --stdio) → 40 (an editor) → 1
	// 30 (cross-ping mcp) → 20 (app-server) → 10 (supervisor with unreadable arguments) → 1
	// 9 (cross-ping hook) → 8 (codex resume) → 7 (codex app-server daemon …, not a supervisor of 8) → 1
	parents := map[int]int{100: 90, 90: 80, 80: 1, 60: 50, 50: 40, 40: 1, 30: 20, 20: 10, 10: 1, 9: 8, 8: 7, 7: 1}
	argv := map[int][]string{
		100: {"/x/cross-ping", "mcp"}, 90: {daemon, "app-server", "--listen", "unix://"},
		80: {daemon, "app-server", "daemon", "pid-update-loop"},
		60: {"/x/cross-ping", "mcp"}, 50: {"/opt/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex", "app-server", "--stdio"},
		40: {"/Applications/Editor.app/Contents/MacOS/Editor"},
		30: {"/x/cross-ping", "mcp"}, 20: {daemon, "app-server", "--listen", "unix://"},
		9: {"/x/cross-ping", "hook"}, 8: {"/opt/bin/codex", "resume"}, 7: {daemon, "app-server", "daemon", "pid-update-loop"},
	}
	parentOf := func(pid int) (int, bool) { next, ok := parents[pid]; return next, ok }
	argsOf := func(pid int) ([]string, bool) { a, ok := argv[pid]; return a, ok }
	for start, want := range map[int]int{100: 80, 90: 80, 60: 50, 30: 20, 9: 8} {
		if provider, pid, ok := findHost(start, parentOf, argsOf, noApp); !ok || provider != ProviderCodex || pid != want {
			t.Errorf("findHost(%d) = %s, %d, %v; want codex %d", start, provider, pid, ok, want)
		}
	}
}

// The desktop app's agent host is an agy host, recognized by its executable path before its
// arguments are read; the nearest host still wins.
func TestFindHostApp(t *testing.T) {
	// 100 (cross-ping mcp) → 90 (app agent host) → 80 (app) → 1; 60 (sh) → 50 (claude) → 40 (app agent host)
	parents := map[int]int{100: 90, 90: 80, 80: 1, 60: 50, 50: 40, 40: 1}
	argv := map[int][]string{
		100: {"/x/cross-ping", "mcp", "--provider", "agy"},
		90:  {"/Applications/Antigravity.app/Contents/Resources/bin/language_server"},
		80:  {"/Applications/Antigravity.app/Contents/MacOS/Antigravity"},
		60:  {"/bin/sh"}, 50: {"/usr/local/bin/claude"}, // 40: arguments unreadable
	}
	parentOf := func(pid int) (int, bool) { next, ok := parents[pid]; return next, ok }
	argsOf := func(pid int) ([]string, bool) { a, ok := argv[pid]; return a, ok }
	isApp := func(pid int) bool { return pid == 90 || pid == 40 }

	if provider, pid, ok := findHost(100, parentOf, argsOf, isApp); !ok || provider != ProviderAgy || pid != 90 {
		t.Errorf("findHost(100) = %s, %d, %v; want the app agent host agy 90", provider, pid, ok)
	}
	if provider, pid, ok := findHost(60, parentOf, argsOf, isApp); !ok || provider != ProviderClaude || pid != 50 {
		t.Errorf("findHost(60) = %s, %d, %v; want the nearer claude 50", provider, pid, ok)
	}
	if provider, pid, ok := findHost(40, parentOf, argsOf, isApp); !ok || provider != ProviderAgy || pid != 40 {
		t.Errorf("findHost(40) = %s, %d, %v; the executable path decides before the arguments", provider, pid, ok)
	}
	if provider, pid, ok := findHost(100, parentOf, argsOf, noApp); ok {
		t.Errorf("findHost(100) without the executable path = %s, %d; arguments alone must not make an app host", provider, pid)
	}
}

// Executable paths of the desktop app's agent host per platform.
func TestAppExecutable(t *testing.T) {
	cases := []struct {
		goos, path string
		want       bool
	}{
		{"darwin", "/Applications/Antigravity.app/Contents/Resources/bin/language_server", true},
		{"darwin", "/Users/x/Applications/Antigravity.app/Contents/Resources/bin/language_server", true},
		{"darwin", "Antigravity.app/Contents/Resources/bin/language_server", false},
		{"darwin", "/Applications/NotAntigravity.app/Contents/Resources/bin/language_server", false},
		{"darwin", "/Applications/Antigravity.app/Contents/Resources/bin/language_server_old", false},
		{"darwin", "/usr/local/bin/agy", false},
		{"darwin", "", false},
		{"windows", `C:\Users\x\AppData\Local\Programs\Antigravity\resources\bin\language_server.exe`, true},
		{"windows", `C:\PROGRAM FILES\ANTIGRAVITY\RESOURCES\BIN\LANGUAGE_SERVER.EXE`, true},
		{"windows", `C:\x\NotAntigravity\resources\bin\language_server.exe`, false},
		{"windows", `\Antigravity\resources\bin\language_server.exe`, false},
		{"windows", "/Applications/Antigravity.app/Contents/Resources/bin/language_server", false},
		{"linux", "/Applications/Antigravity.app/Contents/Resources/bin/language_server", false},
	}
	for _, c := range cases {
		if got := appExecutable(c.goos, c.path); got != c.want {
			t.Errorf("appExecutable(%s, %q) = %v, want %v", c.goos, c.path, got, c.want)
		}
	}
}

// Fake codex executables for the probe: short sh scripts.
const (
	newCodex = `if [ "$1" = "--version" ]; then echo "codex-cli 9.9.9"; exit 0; fi
if [ "$1" = "queue" ] && [ "$2" = "--help" ]; then echo "Usage: codex queue [OPTIONS] --thread <THREAD> --message <TEXT>"; exit 0; fi
exit 1`
	oldCodex = `if [ "$1" = "--version" ]; then echo "codex-cli 0.100.0"; exit 0; fi
echo "Codex CLI"
echo "If no subcommand is specified, options will be forwarded to the interactive CLI."`
	failingHelpCodex = `if [ "$1" = "--version" ]; then echo "codex-cli 9.9.9"; exit 0; fi
echo "error: unexpected argument --thread" >&2
exit 2`
	hangingCodex = `exec sleep 30`
)

func TestProbeCodexQueue(t *testing.T) {
	skipOnWindows(t)
	e := testenv.New(t)

	codex := testenv.Script(t, "", "codex", newCodex)
	if got := ProbeCodexQueue(codex); got.Status != QueueSupported || got.Version != "codex-cli 9.9.9" || got.Executable != codex {
		t.Errorf("new codex: %+v", got)
	}
	if got := ProbeCodexQueue(testenv.Script(t, "", "codex", oldCodex)); got.Status != QueueUnsupported || got.Version != "codex-cli 0.100.0" {
		t.Errorf("old codex: %+v", got)
	}
	// A non-zero exit still yields output (stdout followed by stderr) to judge.
	if got := ProbeCodexQueue(testenv.Script(t, "", "codex", failingHelpCodex)); got.Status != QueueUnsupported {
		t.Errorf("codex whose queue --help fails: %+v", got)
	}
	if got := ProbeCodexQueue(filepath.Join(e.Root, "no-such-codex")); got.Status != QueueMissing {
		t.Errorf("missing codex: %+v", got)
	}
	if got := ProbeCodexQueue(""); got.Status != QueueMissing {
		t.Errorf("empty path: %+v", got)
	}
	previous := probeTimeout
	probeTimeout = 300 * time.Millisecond
	defer func() { probeTimeout = previous }()
	start := time.Now()
	if got := ProbeCodexQueue(testenv.Script(t, "", "codex", hangingCodex)); got.Status != QueueUnknown || got.Version != "" {
		t.Errorf("hanging codex: %+v", got)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("probe took %v despite the timeout", elapsed)
	}
}

func TestFindCodex(t *testing.T) {
	skipOnWindows(t)
	e := testenv.New(t)
	// testenv points CROSS_PING_CODEX_BIN at a missing path; clear it to test the lookup. FindCodex
	// only returns a path here, it never runs it.
	t.Setenv("CROSS_PING_CODEX_BIN", "")
	os.Unsetenv("CROSS_PING_CODEX_BIN")
	if got, err := FindCodex(); err == nil && !filepath.IsAbs(got) {
		t.Fatalf("FindCodex with no codex = %q", got)
	} else if err != nil && err != ErrCodexNotFound {
		t.Fatalf("FindCodex with no codex = %v", err)
	}

	installed := testenv.Host(t, e.Bin, "codex")
	shims := filepath.Join(e.Home, ".cc-pets", "shims")
	if err := os.MkdirAll(shims, 0o700); err != nil {
		t.Fatal(err)
	}
	testenv.Host(t, shims, "codex")
	t.Setenv("PATH", shims+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := FindCodex(); err != nil || got != installed {
		t.Errorf("FindCodex = %q, %v; want %q (skipping the CC Pets shim)", got, err, installed)
	}

	t.Setenv("CROSS_PING_CODEX_BIN", "/opt/custom/codex")
	if got, err := FindCodex(); err != nil || got != "/opt/custom/codex" {
		t.Errorf("FindCodex with CROSS_PING_CODEX_BIN = %q, %v", got, err)
	}
}

// With no codex configured, on PATH or above the caller, a delivery falls back to the executable of
// the target's host while that PID still runs codex with the recorded start time.
func TestFindCodexFor(t *testing.T) {
	skipOnWindows(t)
	e := testenv.New(t)
	host := testenv.StartHost(t, e, ProviderCodex)
	pid := host.Process.Pid
	var started int64
	if !testenv.Eventually(5*time.Second, func() bool {
		argv, ok := Arguments(pid)
		var known bool
		started, known = StartTime(pid)
		return ok && known && MatchesProvider(ProviderCodex, argv)
	}) {
		t.Fatal("the codex host never became readable")
	}
	want := host.Path // argv[0], where the system reports no executable path
	if path, ok := executablePath(pid); ok {
		want = path // darwin: the link's target, as the kernel reports it
	}
	if got, ok := hostCodex(pid, started); !ok || got != want {
		t.Fatalf("hostCodex = %q, %v; want %q", got, ok, want)
	}

	other := exec.Command(testenv.Sleeper(t), "600")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Process.Kill(); other.Wait() })
	otherStarted, _ := StartTime(other.Process.Pid)
	gone := exec.Command(testenv.Sleeper(t), "0")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		pid     int
		started int64
	}{
		"start time 10 s off": {pid, started - 10000},
		"start time unknown":  {pid, 0},
		"another program":     {other.Process.Pid, otherStarted},
		"exited process":      {gone.Process.Pid, started},
		"no host PID":         {0, started},
	} {
		if got, ok := hostCodex(c.pid, c.started); ok {
			t.Errorf("%s: hostCodex = %q", name, got)
		}
	}

	t.Setenv("CROSS_PING_CODEX_BIN", "/opt/custom/codex")
	if got, err := FindCodexFor(pid, started); err != nil || got != "/opt/custom/codex" {
		t.Errorf("FindCodexFor with CROSS_PING_CODEX_BIN = %q, %v", got, err)
	}
	t.Setenv("CROSS_PING_CODEX_BIN", "")
	os.Unsetenv("CROSS_PING_CODEX_BIN")
	t.Setenv("PATH", t.TempDir())
	if found, err := FindCodex(); err == nil {
		t.Skipf("this test runs under a codex host (%s), which FindCodex finds first", found)
	}
	if got, err := FindCodexFor(pid, started); err != nil || got != want {
		t.Errorf("FindCodexFor = %q, %v; want the host's %q", got, err, want)
	}
	if got, err := FindCodexFor(pid, started-10000); err != ErrCodexNotFound {
		t.Errorf("FindCodexFor with a changed start time = %q, %v; want not found", got, err)
	}
}

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX host links and sh scripts")
	}
}

func TestBaseName(t *testing.T) {
	for in, want := range map[string]string{"/a/b/claude": "claude", "claude.exe": "claude", "c:/x/Codex.EXE": "Codex", ".exe": ".exe", "agy": "agy"} {
		if got := baseName(in); got != want {
			t.Errorf("baseName(%q) = %q, want %q", in, got, want)
		}
	}
}
