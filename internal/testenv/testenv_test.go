package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNewIsolatesEnvironment(t *testing.T) {
	t.Setenv("CODEX_THREAD_ID", "outer-thread")
	t.Setenv("FEISHU_APP_SECRET", "outer-secret")
	t.Setenv("CROSS_PING_AGENT", "codex:1")
	t.Setenv("CC_PETS_HOME", "/somewhere")

	t.Run("inside", func(t *testing.T) {
		e := New(t)
		want := map[string]string{
			"HOME":                 e.Home,
			"USERPROFILE":          e.Home,
			"TMPDIR":               e.Tmp,
			"CLAUDE_CONFIG_DIR":    e.ClaudeConfigDir,
			"CODEX_HOME":           e.CodexHome,
			"CROSS_PING_HOME":      e.CrossPingHome,
			"CROSS_PING_STATE_DIR": e.StateDir,
		}
		if got := os.Getenv("CROSS_PING_CODEX_BIN"); got != filepath.Join(e.Root, "no-real-codex") {
			t.Errorf("CROSS_PING_CODEX_BIN = %q; it must point at a missing path inside the root", got)
		}
		if _, err := os.Stat(os.Getenv("CROSS_PING_CODEX_BIN")); !os.IsNotExist(err) {
			t.Errorf("the codex override must not exist: %v", err)
		}
		for name, value := range want {
			if got := os.Getenv(name); got != value {
				t.Errorf("%s = %q, want %q", name, got, value)
			}
		}
		for _, name := range []string{"CODEX_THREAD_ID", "FEISHU_APP_SECRET", "CROSS_PING_AGENT", "CC_PETS_HOME"} {
			if value, ok := os.LookupEnv(name); ok {
				t.Errorf("%s still set to %q", name, value)
			}
		}
		if home, err := os.UserHomeDir(); err != nil || home != e.Home {
			t.Errorf("os.UserHomeDir() = %q, %v; want %q", home, err, e.Home)
		}
		for _, dir := range []string{e.Home, e.Tmp, e.ClaudeConfigDir, e.CodexHome} {
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				t.Errorf("%s should exist as a directory: %v", dir, err)
			}
		}
		for _, dir := range []string{e.CrossPingHome, e.StateDir} {
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("%s should not be created by New: %v", dir, err)
			}
		}
		for _, path := range e.paths() {
			if !strings.HasPrefix(path, e.Root) {
				t.Errorf("%s is outside the root %s", path, e.Root)
			}
		}
	})

	if got := os.Getenv("CODEX_THREAD_ID"); got != "outer-thread" {
		t.Errorf("CODEX_THREAD_ID not restored after the subtest: %q", got)
	}
	if got := os.Getenv("CC_PETS_HOME"); got != "/somewhere" {
		t.Errorf("CC_PETS_HOME not restored after the subtest: %q", got)
	}
}

func TestCheckIsolated(t *testing.T) {
	// A rooted path is absolute on POSIX; Windows also needs a volume.
	root := string(filepath.Separator)
	if runtime.GOOS == "windows" {
		root = `C:\`
	}
	real := filepath.Join(root, "Users", "someone")
	temp := filepath.Join(root, "var", "tmp")
	safe := filepath.Join(temp, "TestX", "001", "home")
	cases := []struct {
		path string
		ok   bool
	}{
		{safe, true},
		{filepath.Join(real, "projects", "x"), true},
		{real, false},
		{filepath.Join(real, ".claude"), false},
		{filepath.Join(real, ".claude", "settings.json"), false},
		{filepath.Join(real, ".claude.json"), false},
		{filepath.Join(real, ".codex", "hooks.json"), false},
		{filepath.Join(real, ".gemini"), false},
		{filepath.Join(real, ".cc-pets", "bridge-slack.json"), false},
		{filepath.Join(real, ".cross-ping", "state"), false},
		{filepath.Join(real, ".claudeX"), true},
		{filepath.Join(temp, "cc-bridge-"+uidString()), false},
		{"relative/path", false},
		// Escapes resolve before the comparison.
		{real + string(filepath.Separator) + filepath.Join("projects", "x") + string(filepath.Separator) + ".." + string(filepath.Separator) + ".." + string(filepath.Separator) + ".codex", false},
		{filepath.Join(real, "projects") + string(filepath.Separator) + ".." + string(filepath.Separator) + "..", true},
	}
	if runtime.GOOS == "windows" {
		// Windows names are case-insensitive, and a rooted path without a volume is relative.
		cases = append(cases, []struct {
			path string
			ok   bool
		}{
			{`c:\users\SOMEONE\.CLAUDE\settings.json`, false},
			{`C:\USERS\someone`, false},
			{`\Users\someone\projects`, false},
		}...)
	}
	for _, c := range cases {
		err := checkIsolated(real, temp, []string{c.path})
		if (err == nil) != c.ok {
			t.Errorf("checkIsolated(%q) = %v, want ok=%v", c.path, err, c.ok)
		}
	}
}

func TestRequireIsolatedRejectsMissingOverrides(t *testing.T) {
	New(t)
	os.Unsetenv("CROSS_PING_STATE_DIR")
	fake := &recordingTB{TB: t}
	func() {
		defer func() { recover() }()
		RequireIsolated(fake)
	}()
	if !fake.failed {
		t.Fatal("RequireIsolated should fail without CROSS_PING_STATE_DIR")
	}
}

func TestNewIsolatesPath(t *testing.T) {
	e := New(t)
	entries := filepath.SplitList(os.Getenv("PATH"))
	if len(entries) != 2 || entries[0] != e.Bin {
		t.Fatalf("PATH = %q, want %s first and one system entry", os.Getenv("PATH"), e.Bin)
	}
	if runtime.GOOS != "windows" {
		if entries[1] != e.Tools {
			t.Fatalf("PATH = %q, want %s second", os.Getenv("PATH"), e.Tools)
		}
		for _, name := range []string{"sh", "sleep"} {
			if found, err := exec.LookPath(name); err != nil || found != filepath.Join(e.Tools, name) {
				t.Errorf("LookPath(%s) = %q, %v; want the link in Tools", name, found, err)
			}
		}
	}
	for _, name := range providerCLIs {
		if found, err := exec.LookPath(name); err == nil {
			t.Errorf("PATH resolves %s to %s before the test puts one there", name, found)
		}
	}

	if runtime.GOOS == "windows" {
		t.Skip("host links are POSIX only")
	}
	codex := Host(t, e.Bin, "codex")
	if found, err := exec.LookPath("codex"); err != nil || found != codex {
		t.Fatalf("LookPath(codex) = %q, %v; want %q", found, err, codex)
	}
	RequireIsolated(t)

	// A provider CLI earlier on PATH, outside e.Bin, must be refused.
	elsewhere := filepath.Join(e.Root, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	Host(t, elsewhere, "claude")
	t.Setenv("PATH", elsewhere+string(os.PathListSeparator)+os.Getenv("PATH"))
	if !fails(t, RequireIsolated) {
		t.Error("RequireIsolated should refuse a claude outside e.Bin")
	}

	// A PATH entry inside a protected directory must be refused.
	if RealHome() != "" {
		t.Setenv("PATH", filepath.Join(RealHome(), ".cc-pets", "shims")+string(os.PathListSeparator)+e.Bin)
		if !fails(t, RequireIsolated) {
			t.Error("RequireIsolated should refuse a PATH entry inside ~/.cc-pets")
		}
	}
}

// A provider CLI installed in a system directory, as Linux packages put claude and codex in
// /usr/bin, is not reachable: only the allowed tools are linked onto PATH.
func TestNewHidesProvidersInSystemDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host links are POSIX only")
	}
	system := t.TempDir()
	for _, name := range append([]string{"sleep", "unlisted"}, providerCLIs...) {
		Host(t, system, name)
	}
	previous := systemDirs
	systemDirs = []string{filepath.Join(t.TempDir(), "missing"), system}
	t.Cleanup(func() { systemDirs = previous })

	e := New(t)
	for _, name := range append([]string{"unlisted", "cat"}, providerCLIs...) {
		if found, err := exec.LookPath(name); err == nil {
			t.Errorf("PATH resolves %s to %s", name, found)
		}
	}
	link := filepath.Join(e.Tools, "sleep")
	if found, err := exec.LookPath("sleep"); err != nil || found != link {
		t.Errorf("LookPath(sleep) = %q, %v; want %q", found, err, link)
	}
	if target, err := os.Readlink(link); err != nil || target != filepath.Join(system, "sleep") {
		t.Errorf("%s -> %q, %v", link, target, err)
	}
}

// fails reports whether check calls Fatalf on its argument.
func fails(t *testing.T, check func(testing.TB)) bool {
	fake := &recordingTB{TB: t}
	func() {
		defer func() { recover() }()
		check(fake)
	}()
	return fake.failed
}

// recordingTB records Fatalf instead of stopping the calling test, so failure paths can be tested.
type recordingTB struct {
	testing.TB
	failed bool
}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.failed = true
	panic("fatal")
}

func (r *recordingTB) Helper() {}

func uidString() string { return strconv.Itoa(os.Getuid()) }

// The stand-ins are links to existing binaries and sh scripts; nothing is built or copied.
func TestHostsAndScripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host links and sh scripts are POSIX only")
	}
	e := New(t)

	sleeper := "/bin/sleep"
	if runtime.GOOS == "linux" {
		var err error
		if sleeper, err = os.Executable(); err != nil {
			t.Fatal(err)
		}
	}
	host := Host(t, "", "claude")
	if target, err := os.Readlink(host); err != nil || target != sleeper || filepath.Base(host) != "claude" {
		t.Errorf("Host = %q -> %q, %v", host, target, err)
	}
	if target, _ := os.Readlink(ShellHost(t, "", "codex")); target != "/bin/sh" {
		t.Errorf("ShellHost points at %q", target)
	}

	started := StartHost(t, e, "agy")
	if base := filepath.Base(started.Path); base != "agy" {
		t.Errorf("StartHost ran %q", started.Path)
	}
	done := make(chan error, 1)
	go func() { done <- started.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the host exited early: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	started.Process.Kill()
	<-done

	script := Script(t, "", "codex", `echo "args: $*"; exit 3`)
	info, err := os.Stat(script)
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("script not executable: %v", err)
	}
	out, err := exec.Command(script, "a", "b c").Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 3 || strings.TrimSpace(string(out)) != "args: a b c" {
		t.Errorf("script output %q, %v", out, err)
	}

	start := time.Now()
	if Eventually(50*time.Millisecond, func() bool { return false }) || time.Since(start) < 50*time.Millisecond {
		t.Error("Eventually should give up after its timeout")
	}
	calls := 0
	if !Eventually(time.Second, func() bool { calls++; return calls == 3 }) || calls != 3 {
		t.Errorf("Eventually stopped after %d calls", calls)
	}
}

// UseGit: the POSIX default is the git linked in Tools; a designated git only adds its own
// directory after Bin, and that directory may not expose a provider CLI.
func TestUseGit(t *testing.T) {
	previous := testGit
	t.Cleanup(func() { testGit = previous })

	if runtime.GOOS != "windows" {
		testGit = ""
		e := New(t)
		before := os.Getenv("PATH")
		if found := e.UseGit(t); found != filepath.Join(e.Tools, "git") || os.Getenv("PATH") != before {
			t.Errorf("UseGit = %q, PATH %q", found, os.Getenv("PATH"))
		}
	}

	e := New(t)
	dir := filepath.Join(e.Root, "git", "cmd")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	testGit = filepath.Join(dir, name)
	if err := os.WriteFile(testGit, nil, 0o700); err != nil { // never run; only its directory is used
		t.Fatal(err)
	}
	if found := e.UseGit(t); found != testGit {
		t.Errorf("UseGit = %q, want %q", found, testGit)
	}
	if entries := filepath.SplitList(os.Getenv("PATH")); len(entries) < 3 || entries[0] != e.Bin || entries[1] != dir {
		t.Errorf("PATH = %q", os.Getenv("PATH"))
	}

	other := New(t)
	Host(t, dir, "claude")
	if !fails(t, func(tb testing.TB) { other.UseGit(tb) }) {
		t.Error("UseGit accepted a directory that exposes claude")
	}
	testGit = "relative" + string(filepath.Separator) + name
	if !fails(t, func(tb testing.TB) { other.UseGit(tb) }) {
		t.Error("UseGit accepted a relative path")
	}
}
