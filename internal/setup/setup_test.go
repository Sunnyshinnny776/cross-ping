package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func writeFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0640); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func applyOK(t *testing.T, action string, opts store.Options, homes []Home) string {
	t.Helper()
	var r bytes.Buffer
	if err := Apply(context.Background(), action, opts, homes, &r); err != nil {
		t.Fatalf("%s: %v\n%s", action, err, r.String())
	}
	return r.String()
}

// Exercise setup-owned hook and permission files. Claude's user-scope MCP
// registration and visibility in each real home are separate host checks.
func TestHookConfigRoundTrip(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	extra := filepath.Join(e.Home, "extra claude")
	if err := os.Mkdir(extra, 0700); err != nil {
		t.Fatal(err)
	}
	claudeFile := filepath.Join(e.ClaudeConfigDir, "settings.json")
	canonical := "{\n  \"z\": 1e+02,\n  \"a\": 1\n}\n"
	writeFixture(t, claudeFile, canonical)
	// Set the mode this round trip must preserve, independent of the caller's umask.
	if err := os.Chmod(claudeFile, 0640); err != nil {
		t.Fatal(err)
	}
	opts := store.Options{Wake: true, EditGuard: true, ClaudeAllow: []string{"send_message"}}
	custom := []Home{{Provider: "claude", Path: extra, Name: "work"}}
	report := applyOK(t, "enable", opts, custom)
	if !strings.Contains(report, "/hooks") {
		t.Fatal(report)
	}
	homes, err := registeredHomes()
	if err != nil || len(homes) < 3 {
		t.Fatal(homes, err)
	}
	for _, h := range homes {
		if got, ok := WrittenHookTimeout(h, "UserPromptSubmit"); !ok || got != hookTimeout(h.Provider, runtime.GOOS == "windows") {
			t.Fatal(h, got, ok)
		}
		if _, ok := WrittenHookTimeout(h, "Notification"); ok {
			t.Fatal("timeout for an event without a cross-ping hook")
		}
	}
	before := map[string]string{}
	for _, p := range []string{claudeFile, filepath.Join(extra, "settings.json"), filepath.Join(e.CodexHome, "hooks.json")} {
		before[p] = fixture(t, p)
		if !strings.Contains(before[p], "--managed-by") {
			t.Fatal(p)
		}
	}
	applyOK(t, "enable", opts, nil)
	for p, want := range before {
		if fixture(t, p) != want {
			t.Fatalf("non-idempotent enable: %s", p)
		}
	}
	opts.EditGuard = false
	opts.Wake = false
	applyOK(t, "configure", opts, nil)
	for p := range before {
		got := fixture(t, p)
		if strings.Contains(got, "PreToolUse") || strings.Contains(got, "asyncRewake") {
			t.Fatalf("disabled hook remains: %s", p)
		}
	}
	// Add a user hook during use; the default-home byte fixture stays pristine.
	customFile := filepath.Join(extra, "settings.json")
	const userHook = `"UserAdded":[{"hooks":[{"type":"command","command":"user-hook"}]}]`
	edited := strings.Replace(fixture(t, customFile), `"hooks": {`, `"hooks": {`+userHook+",", 1)
	if !strings.Contains(edited, userHook) {
		t.Fatal("missing hooks container in custom home")
	}
	writeFixture(t, customFile, edited)
	applyOK(t, "disable", opts, nil)
	applyOK(t, "disable", opts, custom)
	if !sameJSON([]byte(fixture(t, customFile)), []byte(`{"hooks":{`+userHook+`}}`)) {
		t.Fatal("custom-home user hook did not survive disable")
	}
	if got := fixture(t, claudeFile); got != canonical {
		t.Fatalf("canonical settings not restored: %q", got)
	}
	if strings.Contains(fixture(t, filepath.Join(extra, "settings.json")), "cross-ping") {
		t.Fatal("managed entry remains in the extra Claude home")
	}
	if _, err := os.Lstat(filepath.Join(e.CodexHome, "hooks.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("emptied Codex hooks.json was not removed:", err)
	}
	if info, err := os.Stat(claudeFile); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0640 {
		t.Fatalf("mode %v: %v", info, err)
	}
}

func TestCodexApprovalConfigRoundTrip(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("PATH", e.Tmp) // An empty search directory exercises the absent-provider path.
	h := Home{Provider: "codex", Path: e.CodexHome}
	file := filepath.Join(h.Path, "config.toml")
	orig := "[mcp_servers.cross-ping.tools.share_files]\r\napproval_mode = \"approve\"\r\n[user]\r\nn = 1"
	// Start with a known native-server declaration, without asking a host to generate one.
	seed, err := setCodexBlock(orig, server)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, file, seed)
	apply := func(action string, allowed []string) string {
		t.Helper()
		var report bytes.Buffer
		if err := applyCodexServer(t.Context(), h, action, serverEntry{}, allowed, &report, false); err != nil {
			t.Fatal(err)
		}
		got := fixture(t, file)
		if !strings.Contains(report.String(), "Manual share_files approval in "+file) || !strings.HasPrefix(got, orig) {
			t.Fatalf("%s: manual grant or outside bytes changed: %s", action, report.String())
		}
		return got
	}
	suffix := "\r\n[user.added]\r\nv = true\r\n"
	if runtime.GOOS == "windows" {
		// A missing native Codex blocks enable/configure, but must not block removal.
		t.Setenv("CROSS_PING_CODEX_BIN", filepath.Join(e.Tmp, "codex.exe"))
		for _, action := range []string{"enable", "configure"} {
			var report bytes.Buffer
			err := applyCodexServer(t.Context(), h, action, serverEntry{}, []string{"send_message"}, &report, false)
			if err == nil || !strings.Contains(err.Error(), "Native Codex is unavailable") || fixture(t, file) != seed {
				t.Fatalf("%s with missing codex: %v, config %q", action, err, fixture(t, file))
			}
		}
		writeFixture(t, file, seed+suffix)
		for range 2 {
			if got := apply("disable", nil); got != orig+suffix {
				t.Fatalf("config.toml not restored: %q", got)
			}
		}
		return
	}
	installed := apply("enable", []string{"send_message"})
	if !strings.Contains(installed, "[mcp_servers.cross-ping.tools.send_message]") || strings.Count(installed, "[mcp_servers.cross-ping.tools.share_files]") != 1 {
		t.Fatal("expected a managed send_message approval and only the original manual share_files approval")
	}
	if apply("enable", []string{"send_message"}) != installed {
		t.Fatal("non-idempotent enable")
	}
	configured := apply("configure", nil)
	if strings.Contains(configured, "tools.send_message") {
		t.Fatal("approval retained")
	}
	writeFixture(t, file, configured+suffix)
	for range 2 {
		if got := apply("disable", nil); got != orig+suffix {
			t.Fatalf("config.toml not restored: %q", got)
		}
	}
}

func TestAgyConfigRoundTrip(t *testing.T) {
	e := testenv.New(t)
	h := Home{Provider: "agy", Path: filepath.Join(e.Home, ".gemini")}
	mcpFile := filepath.Join(h.Path, "config", "mcp_config.json")
	writeFixture(t, mcpFile, `{"z":1,"mcpServers":{"keep":{"command":"other"}},"a":2}`)
	settings := filepath.Join(h.Path, "antigravity-cli", "settings.json")
	writeFixture(t, settings, `{"permissions":{"allow":["user-rule","mcp(cross-ping/share_files)"]}}`)
	opts := store.Options{EditGuard: true, AgyAllow: []string{"send_message"}}
	apply := func(action string) {
		t.Helper()
		if err := applyHome(t.Context(), h, action, opts, filepath.Join(e.Root, "cross-ping.exe"), &bytes.Buffer{}, false); err != nil {
			t.Fatal(err)
		}
	}
	apply("enable")
	hooks := filepath.Join(h.Path, "config", "hooks.json")
	installed := fixture(t, mcpFile)
	installedHooks := fixture(t, hooks)
	if !strings.Contains(installed, `"cross-ping"`) || !strings.Contains(installedHooks, "PreToolUse") {
		t.Fatal("missing MCP or edit hook in config")
	}
	apply("enable")
	if fixture(t, mcpFile) != installed || fixture(t, hooks) != installedHooks {
		t.Fatal("non-idempotent enable")
	}
	opts.EditGuard = false
	apply("configure")
	if strings.Contains(fixture(t, hooks), "PreToolUse") || !strings.Contains(fixture(t, settings), "mcp(cross-ping/share_files)") {
		t.Fatal("configure retained edit guard or lost manual grant")
	}
	// A server added by the user while enabled must survive removal in its original position.
	edited := strings.Replace(installed, `"keep":`, `"user-added":{"command":"new"},"keep":`, 1)
	if edited == installed {
		t.Fatal("missing original server")
	}
	writeFixture(t, mcpFile, edited)
	apply("disable")
	apply("disable")
	got := fixture(t, mcpFile)
	want := `{"z":1,"mcpServers":{"user-added":{"command":"new"},"keep":{"command":"other"}},"a":2}`
	if !sameJSON([]byte(got), []byte(want)) {
		t.Fatalf("MCP config not restored: %s", got)
	}
	for _, pair := range [][2]string{{"z", "mcpServers"}, {"mcpServers", "a"}, {"user-added", "keep"}} {
		if strings.Index(got, `"`+pair[0]+`"`) >= strings.Index(got, `"`+pair[1]+`"`) {
			t.Fatalf("reordered keys: %s", got)
		}
	}
	if got := fixture(t, settings); !sameJSON([]byte(got), []byte(`{"permissions":{"allow":["user-rule"]}}`)) {
		t.Fatal(got)
	}
}

func TestMalformedAndForeignEntries(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	file := filepath.Join(e.ClaudeConfigDir, "settings.json")
	for _, input := range []string{`{"oops":`, `{"hooks":42}`, `{"permissions":{"allow":"oops"}}`} {
		writeFixture(t, file, input)
		err := Apply(context.Background(), "enable", store.Options{}, nil, &bytes.Buffer{})
		if err == nil || fixture(t, file) != input {
			t.Fatalf("modified %s: %v", input, err)
		}
	}
	writeFixture(t, file, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"foreign"}]}]},"permissions":{"allow":["Read","mcp__cross-ping__share_files"]}}`)
	applyOK(t, "enable", store.Options{}, nil)
	got := fixture(t, file)
	if !strings.Contains(got, "share_files") {
		t.Fatal("lost manual grant")
	}
	mutated := strings.Replace(got, " --managed-by cross-ping", " --managed-by cross-ping --extra", 1)
	if runtime.GOOS == "windows" {
		mutated = strings.Replace(got, `"--agent-home",`, `"--extra", "--agent-home",`, 1)
	}
	writeFixture(t, file, mutated)
	report := applyOK(t, "disable", store.Options{}, nil)
	got = fixture(t, file)
	if !strings.Contains(report, "Modified cross-ping entry") || !strings.Contains(got, "--extra") || !strings.Contains(got, "foreign") || strings.Contains(got, "share_files") {
		t.Fatalf("%s\n%s", got, report)
	}
}

func TestParseAndRecoverHomes(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	custom := filepath.Join(e.Root, "LoSt:Profile")
	if runtime.GOOS == "windows" {
		custom = filepath.Join(e.Root, "LoSt Profile")
	}
	if err := os.Mkdir(custom, 0700); err != nil {
		t.Fatal(err)
	}
	h, rest, err := ParseHomes("enable", []string{"--approve=view", "--HoMe=agy:" + custom, "--HOME-Name", "MyAccount"})
	if err != nil || len(h) != 1 || h[0] != (Home{Provider: "agy", Path: custom, Name: "MyAccount"}) || len(rest) != 1 {
		t.Fatalf("%v %v %v", h, rest, err)
	}
	applyOK(t, "enable", store.Options{EditGuard: true}, h)
	if err = os.RemoveAll(e.CrossPingHome); err != nil {
		t.Fatal(err)
	}
	h, _, err = ParseHomes("disable", []string{"--home", "agy:" + custom})
	if err != nil {
		t.Fatal(err)
	}
	applyOK(t, "disable", store.Options{}, h)
	if _, err := os.Lstat(filepath.Join(custom, "config", "hooks.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("emptied agy hooks.json was not removed:", err)
	}
	for _, args := range [][]string{{"--home"}, {"--home", "x:/tmp"}, {"--home", "agy:relative"}, {"--home-name=x"}} {
		if _, _, err := ParseHomes("disable", args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestRejectedApproval(t *testing.T) {
	e := testenv.New(t)
	err := Apply(context.Background(), "enable", store.Options{AgyAllow: []string{"send_message", "share_files"}}, nil, &bytes.Buffer{})
	if err == nil {
		t.Fatal("accepted restricted grant")
	}
	if _, err := os.Stat(filepath.Join(e.CrossPingHome, "homes.json")); !os.IsNotExist(err) {
		t.Fatalf("wrote registry: %v", err)
	}
}

func TestLocalCodexHome(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX hook commands")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.Root, "absent-claude"))
	t.Setenv("CROSS_PING_CODEX_BIN", filepath.Join(e.Root, "absent-codex"))
	path := filepath.Join(e.CodexHome, "config.toml")
	original := "[profile]\r\nuser = true"
	seed, err := setCodexBlock(original, approved)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, seed)
	var report bytes.Buffer
	if err = ApplyLocal(t.Context(), "enable", store.Options{}, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	configured := fixture(t, path)
	if !strings.Contains(report.String(), "/hooks") || !strings.HasPrefix(configured, original) || !strings.Contains(configured, serverHeader) || strings.Contains(configured, "tools.list_agents") {
		t.Fatal(configured, report.String())
	}
	if err = ApplyLocal(t.Context(), "disable", store.Options{}, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	if got := fixture(t, path); got != original {
		t.Fatalf("configuration not restored: %q", got)
	}
}

func TestOnlyAutoDiscoveredHomesSkipMissingCLI(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "")
	t.Setenv("CROSS_PING_CLAUDE_BIN", filepath.Join(e.Tmp, "missing-claude.exe"))
	t.Setenv("CROSS_PING_CODEX_BIN", filepath.Join(e.Tmp, "missing-codex.exe"))
	agy := filepath.Join(e.Home, ".gemini")
	if err := os.Mkdir(agy, 0700); err != nil {
		t.Fatal(err)
	}
	h := Home{Provider: "codex", Path: e.CodexHome, Name: "codex"}
	var report bytes.Buffer
	if err := ApplyLocal(t.Context(), "enable", store.Options{}, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(e.ClaudeConfigDir, "settings.json"), filepath.Join(e.CodexHome, "hooks.json")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("changed stale auto-discovered home: %s: %v", p, err)
		}
	}
	if !strings.Contains(report.String(), "codex") || !strings.Contains(report.String(), "Skipped") {
		t.Fatal(report.String())
	}
	if _, err := os.Stat(filepath.Join(agy, "config", "hooks.json")); err != nil {
		t.Fatal(err)
	}

	// Registered and explicitly requested Codex homes retain their existing
	// missing-provider semantics, including on a subsequent enable.
	for _, homes := range [][]Home{{h}, nil} {
		report.Reset()
		err := ApplyLocal(t.Context(), "enable", store.Options{}, homes, &report, false)
		if runtime.GOOS == "windows" {
			if err == nil || !strings.Contains(err.Error(), "Native Codex is unavailable") {
				t.Fatalf("required Codex: %v", err)
			}
		} else if err != nil || !strings.Contains(report.String(), "Codex CLI unavailable") {
			t.Fatalf("required Codex: %v, %s", err, report.String())
		}
	}
}

func TestSingleNativeHostDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX native executable paths")
	}
	e := testenv.New(t)
	t.Setenv("PATH", e.Bin)
	t.Setenv("CROSS_PING_CODEX_BIN", "")
	t.Setenv("CROSS_PING_CLAUDE_BIN", "")
	t.Setenv("CROSS_PING_SKIP_MCP", "")
	// A runnable native executable is sufficient for discovery. Neither npm
	// nor any other host is present in this isolated PATH.
	native := testenv.Host(t, e.Bin, "codex")
	if got, err := providerBin("codex"); err != nil || got != native {
		t.Fatalf("Codex native lookup = %q, %v", got, err)
	}
	var report bytes.Buffer
	homes, err := discoverHomes("enable", nil, &configFile{}, true, &report)
	if err != nil || len(homes) != 1 || homes[0].Provider != "codex" {
		t.Fatalf("homes = %+v, %v; report = %s", homes, err, &report)
	}
	missing := filepath.Join(e.Home, "not-started")
	t.Setenv("CODEX_HOME", missing)
	homes, err = discoverHomes("enable", nil, &configFile{}, true, &report)
	if err != nil || len(homes) != 0 {
		t.Fatalf("missing default home: %+v, %v", homes, err)
	}
	if _, err = os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("unexpected default home: %v", err)
	}
	if _, err = discoverHomes("enable", []Home{{Provider: "codex", Path: missing}}, &configFile{}, true, &report); !os.IsNotExist(err) {
		t.Fatalf("explicit missing home: %v", err)
	}
}

func TestAgyEmptyMCPAfterFirstLaunch(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign=%t", foreign), func(t *testing.T) {
			e := testenv.New(t)
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.Root, "unused-claude"))
			t.Setenv("CODEX_HOME", filepath.Join(e.Root, "unused-codex"))
			f := filepath.Join(e.Home, ".gemini", "config", "mcp_config.json")
			writeFixture(t, f, "")
			opts := store.Options{EditGuard: true}
			for range 2 {
				applyOK(t, "enable", opts, nil)
			}
			if !strings.Contains(fixture(t, f), `"cross-ping"`) {
				t.Fatal("missing agy server")
			}
			if foreign {
				writeFixture(t, f, strings.Replace(fixture(t, f), `"mcpServers": {`, `"mcpServers": {"user":{"command":"other"},`, 1))
			}
			applyOK(t, "configure", opts, nil)
			applyOK(t, "disable", opts, nil)
			applyOK(t, "disable", opts, nil)
			if foreign {
				if !sameJSON([]byte(fixture(t, f)), []byte(`{"mcpServers":{"user":{"command":"other"}}}`)) {
					t.Fatal(fixture(t, f))
				}
			} else if fixture(t, f) != "" {
				t.Fatalf("first-launch file not restored: %q", fixture(t, f))
			}
			for _, bad := range []string{" ", "{", "[]"} {
				writeFixture(t, f, bad)
				if err := ApplyLocal(t.Context(), "enable", opts, nil, &bytes.Buffer{}, false); err == nil || fixture(t, f) != bad {
					t.Fatalf("accepted or rewrote %q", bad)
				}
			}
		})
	}
}
