// Package testenv isolates tests from the real user environment.
//
// New points every directory cross-ping or a provider CLI could touch at a fresh temporary tree and
// fails the test if any of them could reach the real home, the real provider configuration or CC
// Pets' state. Host, ShellHost and Script stand in for provider processes without building or
// copying any executable.
//
// New uses t.Setenv, so tests that call it cannot use t.Parallel.
package testenv

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Captured before any test changes the environment.
var (
	originalEnv  = os.Environ()
	originalTemp = os.TempDir()
	realHome     = detectRealHome()
	systemRoot   = os.Getenv("SystemRoot")
	// testGit is the native Git the runner designates for tests that create repositories, as an
	// absolute path to the git executable; New clears CROSS_PING_* afterwards.
	testGit = os.Getenv("CROSS_PING_TEST_GIT")
)

// activeBin is the Bin directory of the environment New most recently set up for a running test;
// tests that use New cannot run in parallel, so there is at most one.
var activeBin string

// Providers whose real CLIs must never be reachable through PATH in a test.
var providerCLIs = []string{"claude", "codex", "agy"}

func detectRealHome() string {
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return filepath.Clean(u.HomeDir)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Clean(home)
	}
	return ""
}

// RealHome is the home directory of the user running the tests, as seen before any test changed
// the environment. It is empty when it cannot be determined.
func RealHome() string { return realHome }

// Env describes one isolated environment. All paths are absolute.
type Env struct {
	Root            string // temporary root of everything below
	Bin             string // first PATH entry, for host links and scripts the test puts there; created
	Tools           string // the rest of PATH on POSIX: links to the allowed system tools; created
	Home            string // HOME and USERPROFILE; created
	Tmp             string // TMPDIR, TEMP and TMP; created
	ClaudeConfigDir string // CLAUDE_CONFIG_DIR; created
	CodexHome       string // CODEX_HOME; created
	CrossPingHome   string // CROSS_PING_HOME; not created
	StateDir        string // CROSS_PING_STATE_DIR; not created

	t testing.TB
}

// Variables that carry an identity or change cross-ping's behavior; New clears them, together with
// every variable whose name starts with one of clearedPrefixes.
var clearedVariables = []string{
	"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "SLACK_APP_TOKEN", "SLACK_BOT_TOKEN",
	"FEISHU_APP_ID", "FEISHU_APP_SECRET",
	"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
}

var clearedPrefixes = []string{"CROSS_PING_", "CC_BRIDGE_", "CC_PETS_"}

// New creates an isolated environment for t and points the process environment at it until t
// ends. The previous values are restored afterwards.
func New(t testing.TB) *Env {
	t.Helper()
	root := t.TempDir()
	e := &Env{
		Root:            root,
		Bin:             filepath.Join(root, "bin"),
		Tools:           filepath.Join(root, "tools"),
		Home:            filepath.Join(root, "home"),
		Tmp:             filepath.Join(root, "tmp"),
		ClaudeConfigDir: filepath.Join(root, "home", ".claude"),
		CodexHome:       filepath.Join(root, "home", ".codex"),
		CrossPingHome:   filepath.Join(root, "home", ".cross-ping"),
		StateDir:        filepath.Join(root, "home", ".cross-ping", "state"),
		t:               t,
	}
	if err := checkIsolated(realHome, originalTemp, e.paths()); err != nil {
		t.Fatalf("testenv: refusing to run: %v", err)
	}
	for _, dir := range []string{e.Bin, e.Tools, e.Home, e.Tmp, e.ClaudeConfigDir, e.CodexHome} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("testenv: %v", err)
		}
	}
	path, err := e.searchPath()
	if err != nil {
		t.Fatalf("testenv: %v", err)
	}

	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		for _, prefix := range clearedPrefixes {
			if strings.HasPrefix(name, prefix) {
				unset(t, name)
			}
		}
	}
	for _, name := range clearedVariables {
		unset(t, name)
	}
	for name, value := range map[string]string{
		"HOME":                 e.Home,
		"USERPROFILE":          e.Home,
		"LOCALAPPDATA":         filepath.Join(e.Home, "AppData", "Local"),
		"APPDATA":              filepath.Join(e.Home, "AppData", "Roaming"),
		"TMPDIR":               e.Tmp,
		"TEMP":                 e.Tmp,
		"TMP":                  e.Tmp,
		"CLAUDE_CONFIG_DIR":    e.ClaudeConfigDir,
		"CODEX_HOME":           e.CodexHome,
		"CROSS_PING_HOME":      e.CrossPingHome,
		"CROSS_PING_STATE_DIR": e.StateDir,
		// Delivery to a Codex session runs `codex queue`; without this, codex lookup could fall back
		// to a real codex the tests run under. A missing path makes every attempt fail to start, so
		// messages fall back to the inbox. Tests that need a codex point it at an sh script.
		"CROSS_PING_CODEX_BIN": filepath.Join(root, "no-real-codex"),
		"PATH":                 path,
	} {
		t.Setenv(name, value)
	}
	previous := activeBin
	activeBin = e.Bin
	t.Cleanup(func() { activeBin = previous })
	RequireIsolated(t)
	return e
}

// systemDirs are where POSIX tests look for the tools they need.
var systemDirs = []string{"/usr/bin", "/bin"}

// systemTools are the only system commands a POSIX test can reach through PATH: those the tests'
// sh scripts and git fixtures run by name. A provider CLI installed next to them, as a Linux
// package manager does in /usr/bin, stays unreachable.
var systemTools = []string{"sh", "sleep", "cat", "ls", "git"}

// searchPath is PATH for a test: Bin first, then on POSIX the Tools directory with a link to each
// system tool found in systemDirs (a missing one is left out, and tests needing it skip), and on
// Windows only System32.
func (e *Env) searchPath() (string, error) {
	if runtime.GOOS == "windows" {
		root := systemRoot
		if root == "" {
			root = `C:\Windows`
		}
		return strings.Join([]string{e.Bin, filepath.Join(root, "System32")}, string(os.PathListSeparator)), nil
	}
	for _, name := range systemTools {
		for _, dir := range systemDirs {
			target := filepath.Join(dir, name)
			if info, err := os.Stat(target); err != nil || info.IsDir() || info.Mode().Perm()&0o111 == 0 {
				continue
			}
			if err := os.Symlink(target, filepath.Join(e.Tools, name)); err != nil {
				return "", err
			}
			break
		}
	}
	return e.Bin + string(os.PathListSeparator) + e.Tools, nil
}

// UseGit makes git available to t and returns its path, for tests that create repositories. On
// POSIX it is the git already linked in Tools. Otherwise only the directory of the runner's
// designated CROSS_PING_TEST_GIT joins PATH, after Bin; without one, or when that directory holds
// a provider CLI, t is skipped or fails rather than reaching the host PATH.
func (e *Env) UseGit(t testing.TB) string {
	t.Helper()
	if runtime.GOOS != "windows" && testGit == "" {
		found, err := exec.LookPath("git")
		if err != nil {
			t.Skip("testenv: git is not installed in " + strings.Join(systemDirs, " or "))
		}
		return found
	}
	if testGit == "" {
		t.Skip("testenv: set CROSS_PING_TEST_GIT to a native git executable to run this test")
	}
	if !filepath.IsAbs(testGit) {
		t.Fatalf("testenv: CROSS_PING_TEST_GIT must be absolute: %q", testGit)
	}
	if info, err := os.Stat(testGit); err != nil || info.IsDir() {
		t.Fatalf("testenv: CROSS_PING_TEST_GIT %q: %v", testGit, err)
	}
	if !strings.EqualFold(strings.TrimSuffix(filepath.Base(testGit), filepath.Ext(testGit)), "git") {
		t.Fatalf("testenv: CROSS_PING_TEST_GIT must name the git executable: %q", testGit)
	}
	entries := filepath.SplitList(os.Getenv("PATH"))
	t.Setenv("PATH", strings.Join(append([]string{entries[0], filepath.Dir(testGit)}, entries[1:]...), string(os.PathListSeparator)))
	RequireIsolated(t)
	return testGit
}

// Environ returns the current process environment, which New has isolated; pass it to
// subprocesses, optionally followed by extra "NAME=value" entries.
func (e *Env) Environ(extra ...string) []string {
	return append(os.Environ(), extra...)
}

func (e *Env) paths() []string {
	return []string{e.Root, e.Bin, e.Tools, e.Home, e.Tmp, e.ClaudeConfigDir, e.CodexHome, e.CrossPingHome, e.StateDir}
}

// RequireIsolated fails t unless the current environment points away from the real home: the
// resolved home directory differs from RealHome, CROSS_PING_HOME and CROSS_PING_STATE_DIR are set
// to isolated paths, no PATH entry lies in a protected directory, and PATH resolves claude, codex
// and agy only to fakes installed in the Bin directory of the active Env. Tests that spawn
// cross-ping or provider CLIs call it (New does).
func RequireIsolated(t testing.TB) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("testenv: cannot resolve the home directory: %v", err)
	}
	paths := []string{home}
	for _, name := range []string{"CROSS_PING_HOME", "CROSS_PING_STATE_DIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		value := os.Getenv(name)
		if value == "" {
			t.Fatalf("testenv: %s is not set; call testenv.New first", name)
		}
		paths = append(paths, value)
	}
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry != "" && filepath.IsAbs(entry) {
			paths = append(paths, entry)
		}
	}
	if err := checkIsolated(realHome, originalTemp, paths); err != nil {
		t.Fatalf("testenv: environment is not isolated: %v", err)
	}
	for _, name := range providerCLIs {
		found, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if activeBin == "" || !samePath(filepath.Dir(found), activeBin) {
			t.Fatalf("testenv: PATH resolves %s to %s, outside the test's fake CLI directory", name, found)
		}
	}
}

// checkIsolated reports an error when any path is the real home itself or lies inside a directory
// that tests must never touch.
func checkIsolated(real, temp string, paths []string) error {
	var protected []string
	if real != "" {
		for _, name := range []string{".claude", ".claude.json", ".codex", ".gemini", ".cc-pets", ".cross-ping"} {
			protected = append(protected, filepath.Join(real, name))
		}
	}
	if temp != "" {
		protected = append(protected, filepath.Join(temp, fmt.Sprintf("cc-bridge-%d", os.Getuid())))
	}
	for _, path := range paths {
		path = filepath.Clean(path)
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s is not an absolute path", path)
		}
		if real != "" && samePath(path, real) {
			return fmt.Errorf("%s is the real home directory", path)
		}
		for _, dir := range protected {
			if samePath(path, dir) || within(path, dir) {
				return fmt.Errorf("%s is inside %s", path, dir)
			}
		}
	}
	return nil
}

// fold makes Windows paths, whose names are case-insensitive, compare by case-folded form.
func fold(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func samePath(a, b string) bool {
	return fold(a) == fold(b)
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(fold(dir), fold(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// unset clears name for the rest of t and restores its previous value afterwards.
func unset(t testing.TB, name string) {
	t.Setenv(name, "")
	os.Unsetenv(name)
}
