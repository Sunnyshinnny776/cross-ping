package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestAgyLocalSetup(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX hook renderer")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.Root, "absent-claude"))
	t.Setenv("CODEX_HOME", filepath.Join(e.Root, "absent-codex"))
	homes := []string{filepath.Join(e.Home, ".gemini"), filepath.Join(e.Root, "other home")}
	fixtures := map[string]string{
		"config/hooks.json":             "{\n  \"other-tool\": {\n    \"Stop\": []\n  }\n}\n",
		"config/mcp_config.json":        "{\n  \"mcpServers\": {\n    \"other-tool\": {\n      \"command\": \"other\"\n    }\n  }\n}\n",
		"antigravity-cli/settings.json": "{\n  \"statusLine\": {\n    \"command\": \"other\"\n  }\n}\n",
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, h := range homes {
		for name, raw := range fixtures {
			path := filepath.Join(h, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, args := range [][]string{{"enable", "--home", "agy:" + homes[1]}, {"configure", "--edit-guard=off"}, {"enable", "--edit-guard=on"}} {
		if rc, out, d := invoke(t, "", args...); rc != 0 {
			t.Fatal(rc, out, d)
		}
		for _, h := range homes {
			var hooks map[string]map[string][]struct {
				Command, Matcher string
				Hooks            []struct{ Command string }
			}
			if err := json.Unmarshal(read(filepath.Join(h, "config/hooks.json")), &hooks); err != nil {
				t.Fatal(err)
			}
			events := hooks["cross-ping"]
			if hooks["other-tool"] == nil {
				t.Fatal(hooks)
			}
			guard := events["PreToolUse"]
			if args[0] == "configure" {
				if len(events) != 3 || len(guard) != 0 {
					t.Fatal(events)
				}
			} else if len(events) != 4 || len(guard) != 1 || guard[0].Matcher != "*" || len(guard[0].Hooks) != 1 || !strings.HasSuffix(guard[0].Hooks[0].Command, " --event PreToolUse") {
				t.Fatal(events)
			}
			for _, event := range []string{"SessionStart", "PreInvocation", "Stop"} {
				if len(events[event]) != 1 || !strings.HasSuffix(events[event][0].Command, " --event "+event) {
					t.Fatal(events)
				}
			}
			var config struct {
				MCPServers map[string]struct {
					Command string
					Args    []string
				}
			}
			if err := json.Unmarshal(read(filepath.Join(h, "config/mcp_config.json")), &config); err != nil {
				t.Fatal(err)
			}
			cp := config.MCPServers["cross-ping"]
			if !filepath.IsAbs(cp.Command) || !slices.Equal(cp.Args, []string{"mcp", "--provider", "agy"}) || config.MCPServers["other-tool"].Command != "other" {
				t.Fatal(config)
			}
		}
	}
	if rc, _, d := invoke(t, "", "disable"); rc != 0 {
		t.Fatal(d)
	}
	for _, h := range homes {
		for name, raw := range fixtures {
			if data := read(filepath.Join(h, name)); string(data) != raw {
				t.Fatalf("%s not restored: %s", name, data)
			}
		}
	}
}

// Enable registers the Antigravity App Sidecar only in the default root, keeps other
// Sidecars and settings, refuses a foreign Sidecar of the same name, and disable restores the files.
func TestAgyAppSidecarSetup(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX hook renderer")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.Root, "absent-claude"))
	t.Setenv("CODEX_HOME", filepath.Join(e.Root, "absent-codex"))
	app, other := filepath.Join(e.Home, ".gemini"), filepath.Join(e.Root, "other home")
	const config = "{\n  \"plugins\": {\n    \"p\": {\n      \"enabled\": true\n    }\n  },\n  \"sidecars\": {\n    \"mine\": {\n      \"enabled\": true\n    }\n  }\n}\n"
	manifest := filepath.Join(app, "config/sidecars/cross-ping/sidecar.json")
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, h := range []string{app, other} {
		write(filepath.Join(h, "config/config.json"), config)
		write(filepath.Join(h, "config/sidecars/mine/sidecar.json"), `{"command":"mine"}`)
	}

	for _, args := range [][]string{{"enable", "--home", "agy:" + other}, {"configure", "--wake=off"}} {
		rc, out, d := invoke(t, "", args...)
		if rc != 0 {
			t.Fatal(rc, out, d)
		}
		if args[0] == "enable" && strings.Count(out, "Restart the Antigravity App to load the cross-ping Sidecar.") != 1 {
			t.Fatal(out)
		}
		var m struct {
			DisplayName   string `json:"display_name"`
			Description   string
			Command       string
			Args          []string
			RestartPolicy string `json:"restart_policy"`
			Env           map[string]string
		}
		if err := json.Unmarshal([]byte(read(manifest)), &m); err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(m.Command) || !slices.Equal(m.Args, []string{"agy-app-sidecar"}) || m.RestartPolicy != "on-failure" ||
			m.DisplayName != "cross-ping" || m.Env["CROSS_PING_HOME"] != e.CrossPingHome || m.Env["CROSS_PING_STATE_DIR"] != e.StateDir {
			t.Fatal(m)
		}
		var c struct {
			Plugins  map[string]map[string]bool
			Sidecars map[string]map[string]bool
		}
		if err := json.Unmarshal([]byte(read(filepath.Join(app, "config/config.json"))), &c); err != nil {
			t.Fatal(err)
		}
		if !c.Sidecars["cross-ping"]["enabled"] || !c.Sidecars["mine"]["enabled"] || !c.Plugins["p"]["enabled"] {
			t.Fatal(c)
		}
		if read(filepath.Join(other, "config/config.json")) != config {
			t.Fatal("Sidecar registered outside the App's default root")
		}
		if _, err := os.Stat(filepath.Join(other, "config/sidecars/cross-ping")); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if rc, out, d := invoke(t, "", "disable"); rc != 0 {
		t.Fatal(rc, out, d)
	}
	if read(filepath.Join(app, "config/config.json")) != config || read(filepath.Join(app, "config/sidecars/mine/sidecar.json")) != `{"command":"mine"}` {
		t.Fatal("not restored")
	}
	if _, err := os.Stat(filepath.Dir(manifest)); !os.IsNotExist(err) {
		t.Fatal("Sidecar directory left behind", err)
	}

	// A foreign Sidecar named cross-ping, as a manifest or as a config entry, blocks enable of
	// that root before any write and survives disable.
	foreignConfig := strings.Replace(config, `"mine"`, `"cross-ping"`, 1)
	for _, seed := range []struct{ manifest, config string }{{`{"command":"x","args":[]}`, config}, {"", foreignConfig}} {
		write(filepath.Join(app, "config/config.json"), seed.config)
		if seed.manifest != "" {
			write(manifest, seed.manifest)
		}
		// An earlier disable may have removed the emptied hooks file; compare raw bytes.
		hooks, _ := os.ReadFile(filepath.Join(app, "config/hooks.json"))
		rc, out, d := invoke(t, "", "enable")
		if rc != 1 || !strings.Contains(d, "Antigravity Sidecar name cross-ping is already in use") {
			t.Fatal(rc, out, d)
		}
		if after, _ := os.ReadFile(filepath.Join(app, "config/hooks.json")); string(after) != string(hooks) {
			t.Fatal("hooks written despite the conflict")
		}
		if rc, out, d := invoke(t, "", "disable"); rc != 0 {
			t.Fatal(rc, out, d)
		}
		if read(filepath.Join(app, "config/config.json")) != seed.config {
			t.Fatal("foreign entry changed")
		}
		if seed.manifest != "" {
			if read(manifest) != seed.manifest {
				t.Fatal("foreign manifest changed")
			}
			os.RemoveAll(filepath.Dir(manifest))
		}
	}
}
