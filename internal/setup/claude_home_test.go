package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestClaudeUserMCPHome(t *testing.T) {
	e := testenv.New(t)
	custom := filepath.Join(e.Home, "work account")
	if err := os.Mkdir(custom, 0700); err != nil {
		t.Fatal(err)
	}
	officialFile := filepath.Join(e.Home, ".claude.json")
	customFile := filepath.Join(custom, ".claude.json")
	nestedFile := filepath.Join(e.ClaudeConfigDir, ".claude.json")
	// A stale entry at the other possible default location must not be selected.
	writeFixture(t, nestedFile, `{"mcpServers":{"cross-ping":{"command":"stale"}}}`)
	type target struct{ name, dir, file, override string }
	cases := []target{
		{"official", e.ClaudeConfigDir, officialFile, ""},
		{"custom", custom, customFile, custom},
	}
	if runtime.GOOS != "windows" {
		alias := filepath.Join(e.Root, "official-alias")
		if err := os.Symlink(e.ClaudeConfigDir, alias); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, target{"official alias", alias, officialFile, ""})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Always start with a conflicting override inherited from the caller.
			parent := filepath.Join(e.Root, "other-account")
			t.Setenv("CLAUDE_CONFIG_DIR", parent)
			t.Setenv("CROSS_PING_CLAUDE_BIN", filepath.Join(e.Root, "uninstalled-claude"))
			writeFixture(t, officialFile, `{"mcpServers":{"cross-ping":{"command":"official","args":["mcp"]}}}`)
			writeFixture(t, customFile, `{"mcpServers":{"cross-ping":{"command":"custom","args":["mcp"]}}}`)
			targets, err := claudeMCPTargets(tc.dir, false)
			if err != nil || len(targets) != 1 {
				t.Fatalf("targets: %+v, %v", targets, err)
			}
			file, env := targets[0].file, targets[0].environment()
			if err != nil || file != tc.file {
				t.Fatalf("MCP file = %q, %v; want %q", file, err, tc.file)
			}
			var overrides []string
			for _, entry := range env {
				if value, ok := strings.CutPrefix(entry, "CLAUDE_CONFIG_DIR="); ok {
					overrides = append(overrides, value)
				}
			}
			var want []string
			if tc.override != "" {
				want = []string{tc.override}
			}
			if !slices.Equal(overrides, want) {
				t.Fatalf("child overrides = %q; want %q", overrides, want)
			}
			if os.Getenv("CLAUDE_CONFIG_DIR") != parent {
				t.Fatal("parent environment changed")
			}

			expected := "official"
			if tc.dir == custom {
				expected = "custom"
			}
			server, err := readClaudeServer(file)
			if err != nil || server == nil || server.Command != expected {
				t.Fatalf("readback = %+v, %v; want %s", server, err, expected)
			}
			// The selected registration already matches. Both operations can
			// finish using fixture readback alone with no provider installed.
			known := map[string]bool{expected: true}
			h := Home{Provider: "claude", Path: tc.dir}
			if err := applyClaudeServer(t.Context(), h, "enable", *server, known); err != nil {
				t.Fatal(err)
			}
			writeFixture(t, file, `{"mcpServers":{"user-added":{"command":"other"}}}`)
			if err := applyClaudeServer(t.Context(), h, "disable", *server, known); err != nil {
				t.Fatal(err)
			}
			if got := fixture(t, nestedFile); !strings.Contains(got, "stale") {
				t.Fatal("unexpected change at alternate path")
			}
			if runtime.GOOS != "windows" {
				// Inspect the actual child environment with the system shell.
				// The shell only prints a variable; it does not emulate Claude.
				got, err := runProvider(t.Context(), "/bin/sh", tc.dir, env, "-c", `printf '%s' "${CLAUDE_CONFIG_DIR-<unset>}"`)
				want := tc.override
				if want == "" {
					want = "<unset>"
				}
				if err != nil || string(got) != want {
					t.Fatalf("child CLAUDE_CONFIG_DIR = %q (%v), want %q", got, err, want)
				}
			}
		})
	}
}

func TestClaudeExplicitDefaultMCP(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CLAUDE_CONFIG_DIR", e.ClaudeConfigDir)
	targets, err := claudeMCPTargets(e.ClaudeConfigDir, false)
	want := filepath.Join(e.ClaudeConfigDir, ".claude.json")
	if err != nil || len(targets) != 1 || targets[0].file != want || !slices.Contains(targets[0].environment(), "CLAUDE_CONFIG_DIR="+e.ClaudeConfigDir) {
		t.Fatalf("explicit default: targets %+v, err %v", targets, err)
	}
	for _, override := range []string{e.ClaudeConfigDir, ""} {
		t.Setenv("CLAUDE_CONFIG_DIR", override)
		targets, err := claudeMCPTargets(e.ClaudeConfigDir, true)
		if err != nil || !slices.Equal(targets, []claudeMCPTarget{{file: filepath.Join(e.Home, ".claude.json")}, {file: want, override: e.ClaudeConfigDir}}) {
			t.Fatalf("uninstall with override %q: targets %+v, err %v", override, targets, err)
		}
	}
}

func TestClaudeDisableAfterEnvironmentChange(t *testing.T) {
	e := testenv.New(t)
	plain := filepath.Join(e.Home, ".claude.json")
	nested := filepath.Join(e.ClaudeConfigDir, ".claude.json")
	const foreign = `{"mcpServers":{"cross-ping":{"command":"user-server","args":["mcp"]}}}`
	const owned = `{"mcpServers":{"cross-ping":{"command":"owned","args":["mcp"]}}}`
	for _, tc := range []struct{ override, active, old string }{{"", plain, nested}, {e.ClaudeConfigDir, nested, plain}} {
		t.Setenv("CLAUDE_CONFIG_DIR", tc.override)
		t.Setenv("CROSS_PING_CLAUDE_BIN", filepath.Join(e.Tmp, "absent-claude"))
		writeFixture(t, tc.active, foreign)
		writeFixture(t, tc.old, owned)
		err := applyClaudeServer(t.Context(), Home{Provider: "claude", Path: e.ClaudeConfigDir}, "disable", serverEntry{Command: "owned", Args: []string{"mcp"}}, map[string]bool{"owned": true})
		// A missing CLI must report the pending removal at the old location.
		// The name conflict at the active location belongs to the user.
		if err == nil || !strings.Contains(err.Error(), tc.old) || fixture(t, tc.active) != foreign || fixture(t, tc.old) != owned {
			t.Fatalf("disable with override %q: %v", tc.override, err)
		}
	}
}
