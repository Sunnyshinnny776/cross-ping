package setup

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// A failed provider command reports its own reason, not only the exit status.
func TestRunProviderReportsStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh stand-in")
	}
	e := testenv.New(t)
	long := strings.Repeat("é", 250)
	_, err := runProvider(t.Context(), "/bin/sh", e.Home, nil, "-c", "echo '  "+long+"' >&2; echo second >&2; exit 2")
	if _, reason, _ := strings.Cut(errText(err), ": exit status 2: "); reason != strings.Repeat("é", 200) {
		t.Fatalf("%v", err)
	}
	if _, err := runProvider(t.Context(), "/bin/sh", e.Home, nil, "-c", "exit 3"); err == nil || !strings.HasSuffix(err.Error(), "exit status 3") {
		t.Fatalf("%v", err)
	}
}

// A provider command killed at the limit is reported as a timeout, not as its exit status.
func TestRunProviderReportsTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh stand-in")
	}
	e := testenv.New(t)
	if providerTimeout != time.Minute {
		t.Fatal(providerTimeout)
	}
	defer func(saved time.Duration) { providerTimeout = saved }(providerTimeout)
	providerTimeout = 100 * time.Millisecond
	_, err := runProvider(t.Context(), "/bin/sh", e.Home, nil, "-c", "exec sleep 5")
	if !strings.HasSuffix(errText(err), ": timed out after 100ms") {
		t.Fatalf("%v", err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestHookTimeouts(t *testing.T) {
	if hookTimeout("codex", true) != 30*time.Second || hookTimeout("codex", false) != HookTimeout ||
		hookTimeout("claude", true) != HookTimeout || hookTimeout("agy", true) != HookTimeout {
		t.Fatal("Codex on Windows gets 30 s, every other host HookTimeout")
	}
}

// Claude watch hooks get the 24 h timeout; one-hour watches from earlier builds are
// replaced in place on enable and removed on disable.
func TestClaudeWatchTimeoutUpgrade(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	opts := store.Options{Wake: true, EditGuard: true}
	applyOK(t, "enable", opts, nil)
	path := filepath.Join(e.ClaudeConfigDir, "settings.json")
	current := fixture(t, path)
	if strings.Count(current, `"timeout": 86400`) != 2 || strings.Count(current, `"asyncRewake": true`) != 2 {
		t.Fatal(current)
	}
	writeFixture(t, path, strings.ReplaceAll(current, `"timeout": 86400`, `"timeout": 3600`))
	if report := applyOK(t, "enable", opts, nil); fixture(t, path) != current || strings.Contains(report, "Modified cross-ping entry") {
		t.Fatal(report, fixture(t, path))
	}
	writeFixture(t, path, strings.ReplaceAll(current, `"timeout": 86400`, `"timeout": 3600`))
	applyOK(t, "disable", opts, nil)
	if got := fixture(t, path); strings.Contains(got, "--managed-by") {
		t.Fatal(got)
	}
}
