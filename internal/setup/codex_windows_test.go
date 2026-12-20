package setup

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Observe the native argv and stdin of this test process when invoked by real
// PowerShell. It does not act as a Codex process or perform a registration.
func TestMain(m *testing.M) {
	if os.Getenv("XP_SETUP_ARGV_PROBE") == "1" {
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			os.Exit(1)
		}
		if json.NewEncoder(os.Stdout).Encode(struct {
			Args  []string
			Input string
		}{os.Args[1:], string(input)}) != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func TestWindowsNativeHookArgv(t *testing.T) {
	e := testenv.New(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XP_SETUP_ARGV_PROBE", "1")
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	h := hookCommand{Binary: bin, Provider: "codex", Role: "hook", Home: filepath.Join(e.Home, "名字 O'Brien & (`$x) %PATH% !var! “q”")}
	cmd, err := h.renderWindows()
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command(shell, "-NoProfile", "-NonInteractive", "-Command", cmd)
	const data = `{"cwd":"工作目录","hook_event_name":"SessionStart"}`
	run.Stdin = strings.NewReader(data)
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("PowerShell: %s, %v", out, err)
	}
	var got struct {
		Args  []string
		Input string
	}
	want := []string{"hook", "--provider", "codex", "--managed-by", "cross-ping", "--agent-home", h.Home}
	if err = json.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got.Args, want) || got.Input != data {
		t.Fatalf("got %q, input %q, err %v", got.Args, got.Input, err)
	}
}

func TestWindowsClaudeExecArgv(t *testing.T) {
	e := testenv.New(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XP_SETUP_ARGV_PROBE", "1")
	payload := "{\"session_id\":\"probe\",\"cwd\":\"原始路径\"}\r\n"
	for _, role := range []string{"hook", "watch"} {
		home := filepath.Join(e.Home, "空 格 O'Brien & %PATH% !x!")
		h := hookCommand{Binary: bin, Provider: "claude", Role: role, Home: home}
		i, err := h.invocation(true)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), i.Command, i.Args...)
		cmd.Stdin = strings.NewReader(payload)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Args  []string
			Input string
		}
		want := []string{role, "--provider", "claude", "--managed-by", "cross-ping", "--agent-home", home}
		if err = json.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got.Args, want) || got.Input != payload {
			t.Fatalf("child response: %+v, %v", got, err)
		}
	}
}

func TestWindowsProviderHookSetup(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	other := filepath.Join(e.Home, ".gemini")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(e.ClaudeConfigDir, "settings.json")
	const originalClaude = `{"userSetting":true}`
	writeFixture(t, foreign, originalClaude)
	for _, p := range []string{"agy", "claude"} {
		if _, _, err := ParseHomes("disable", []string{"--home", p + ":" + other}); err != nil {
			t.Fatal("rejected Windows home", p, err)
		}
	}
	path := filepath.Join(e.CodexHome, "hooks.json")
	writeFixture(t, path, `{"extra":123,"hooks":{"Stop":[{"hooks":[{"command":"user-hook","type":"command"}]}]}}`)
	before := fixture(t, path)
	var report bytes.Buffer
	opts := store.Options{Wake: true, EditGuard: true}
	for range 2 {
		if err := ApplyLocal(t.Context(), "enable", opts, nil, &report, false); err != nil {
			t.Fatal(err)
		}
	}
	installed := fixture(t, path)
	if strings.Count(installed, "--managed-by cross-ping") != 5 || !strings.Contains(installed, "user-hook") {
		t.Fatal(installed)
	}
	var claude struct {
		Hooks map[string][]struct {
			Hooks []struct {
				hookInvocation
				AsyncRewake bool
				Timeout     int
			}
		}
	}
	if err := json.Unmarshal([]byte(fixture(t, foreign)), &claude); err != nil {
		t.Fatal(err)
	}
	var hooks, watches int
	for event, groups := range claude.Hooks {
		for _, group := range groups {
			for _, handler := range group.Hooks {
				h, ok := handler.parse("claude", true)
				if !ok || h.Home != e.ClaudeConfigDir {
					t.Fatal(event, handler)
				}
				if h.Role == "watch" {
					if (event != "SessionStart" && event != "Stop") || !handler.AsyncRewake || handler.Timeout != 86400 {
						t.Fatal(event, handler)
					}
					watches++
				} else {
					if handler.AsyncRewake || handler.Timeout != 10 { // Claude keeps HookTimeout
						t.Fatal(event, handler)
					}
					hooks++
				}
			}
		}
	}
	if hooks != 5 || watches != 2 {
		t.Fatalf("Claude hooks %d, watchers %d", hooks, watches)
	}
	homes, err := registeredHomes()
	if err != nil || len(homes) != 3 {
		t.Fatal(homes, err)
	}
	if missing, err := ReportInstallations(io.Discard, opts); err != nil || len(missing) > 0 {
		t.Fatal(missing, err)
	}
	if err := ApplyLocal(t.Context(), "disable", opts, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	if !sameJSON([]byte(fixture(t, path)), []byte(before)) || !sameJSON([]byte(fixture(t, foreign)), []byte(originalClaude)) {
		t.Fatal(fixture(t, path))
	}
	// The marker is intact, but the user has extended the command's argument list.
	var doc struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err = json.Unmarshal([]byte(installed), &doc); err != nil {
		t.Fatal(err)
	}
	owned := doc.Hooks["SessionStart"][0].Hooks[0].Command
	var obj map[string]any
	if err = json.Unmarshal([]byte(installed), &obj); err != nil {
		t.Fatal(err)
	}
	groups := obj["hooks"].(map[string]any)["SessionStart"].([]any)
	handler := groups[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	handler["command"] = owned + " --changed"
	changed, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, string(changed))
	report.Reset()
	if err := ApplyLocal(t.Context(), "disable", opts, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fixture(t, path), "--changed") || !strings.Contains(report.String(), "left in place") {
		t.Fatal(report.String(), fixture(t, path))
	}
}

func TestWindowsNpmCodexMCPUsesNativeBinary(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_CODEX_BIN", "")
	t.Setenv("PATH", e.Bin)
	arch, triple := "x64", "x86_64-pc-windows-msvc"
	if runtime.GOARCH == "arm64" {
		arch, triple = "arm64", "aarch64-pc-windows-msvc"
	}
	modules := filepath.Join(e.Bin, "node_modules", "@openai")
	writeFixture(t, filepath.Join(e.Bin, "codex.cmd"), "must never execute")
	writeFixture(t, filepath.Join(modules, "codex", "package.json"), `{"name":"@openai/codex"}`)
	native := filepath.Join(modules, "codex-win32-"+arch, "vendor", triple, "bin", "codex.exe")
	writeFixture(t, native, "path fixture")
	if got, err := providerBin("codex"); err != nil || got != native {
		t.Fatalf("setup: %q, %v", got, err)
	}
	if got := desiredServer("cross-ping.exe", false).Env["CROSS_PING_CODEX_BIN"]; got != native {
		t.Fatalf("MCP queue override = %q, want %q", got, native)
	}
	if got, err := proc.FindCodex(); err != nil || got != native {
		t.Fatalf("queue: %q, %v", got, err)
	}
}

// Codex hooks written by earlier builds with the 10 s timeout stay ours: enable replaces them
// with the 30 s handler instead of adding a second set, and disable removes them.
func TestWindowsCodexLegacyHookTimeout(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	opts := store.Options{Wake: true, EditGuard: true}
	var report bytes.Buffer
	if err := ApplyLocal(t.Context(), "enable", opts, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.CodexHome, "hooks.json")
	current := fixture(t, path)
	if strings.Count(current, `"timeout": 30`) != 5 {
		t.Fatal(current)
	}
	writeFixture(t, path, strings.ReplaceAll(current, `"timeout": 30`, `"timeout": 10`))
	report.Reset()
	if err := ApplyLocal(t.Context(), "enable", opts, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	if got := fixture(t, path); got != current || strings.Contains(report.String(), "Modified cross-ping entry") {
		t.Fatal(report.String(), got)
	}
	writeFixture(t, path, strings.ReplaceAll(current, `"timeout": 30`, `"timeout": 10`))
	if err := ApplyLocal(t.Context(), "disable", opts, nil, &report, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("legacy hooks left after disable:", err)
	}
}
