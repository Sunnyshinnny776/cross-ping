package cli

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestCodexApprovalRepair(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("offline Codex setup requires a native CLI on Windows")
	}
	for _, outside := range []bool{false, true} {
		t.Run(fmt.Sprintf("outside=%v", outside), func(t *testing.T) {
			e := testenv.New(t)
			t.Setenv("CROSS_PING_CODEX_BIN", filepath.Join(e.Root, "absent"))
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.Root, "absent-claude"))
			conf := filepath.Join(e.CodexHome, "config.toml")
			hooks := filepath.Join(e.CodexHome, "hooks.json")
			body := "[mcp_servers.cross-ping]\ncommand = \"/opt/bin/cross-ping\"\nargs = [\"mcp\"]\n"
			footer := fmt.Sprintf("# cross-ping separator=0 sha256=%x\n# <<< cross-ping <<<\n", sha256.Sum256([]byte(body)))
			table := "\n[mcp_servers.cross-ping.tools.send_message]\napproval_mode = \"approve\"\n"
			doc := "# >>> cross-ping >>>\n" + body
			if outside {
				doc += footer + table
			} else {
				doc += table + footer
			}
			doc += "\n[other]\nkeep = 1\n"
			if err := os.WriteFile(conf, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			opts := store.DefaultOptions()
			opts.CodexApprove = []string{"send_message"}
			opts.ClaudeAllow = []string{"list_agents"}
			opts.AgyAllow = []string{"set_name"}
			if err := store.SetEnabled(true, opts); err != nil {
				t.Fatal(err)
			}
			read := func() string {
				b, err := os.ReadFile(conf)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			for _, args := range [][]string{{"enable"}, {"enable", "--approve", "send_message"}, {"enable", "--codex-approve", "list_agents"}, {"configure", "--codex-approve", "send_message"}} {
				rc, _, diag := invoke(t, "", args...)
				if rc == 0 || read() != doc {
					t.Fatal("unexpected overwrite", args, diag)
				}
				if len(args) == 1 && !strings.Contains(diag, "enable --codex-approve send_message") {
					t.Fatal("missing repair hint", diag)
				}
			}
			if rc, out, diag := invoke(t, "", "status"); rc != 0 || !strings.Contains(out, "codex") || !strings.Contains(out, "MCP=conflict") || !strings.Contains(out, "hooks=0/5") {
				t.Fatal(out, diag)
			}
			if rc, _, diag := invoke(t, "", "enable", "--codex-approve", "send_message"); rc != 0 {
				t.Fatal(diag)
			}
			got := read()
			if strings.Count(got, "tools.send_message]") != 1 || !strings.Contains(got, "[other]\nkeep = 1\n") {
				t.Fatal(got)
			}
			saved := store.CurrentOptions()
			if !slices.Equal(saved.CodexApprove, []string{"send_message"}) || !slices.Equal(saved.ClaudeAllow, opts.ClaudeAllow) || !slices.Equal(saved.AgyAllow, opts.AgyAllow) {
				t.Fatal(saved)
			}
			b, err := os.ReadFile(hooks)
			if err != nil || !strings.Contains(string(b), "SessionStart") {
				t.Fatal("missing hooks", err)
			}
			if rc, out, diag := invoke(t, "", "status"); rc != 0 || !strings.Contains(out, "MCP=managed") || !strings.Contains(out, "hooks=5/5") {
				t.Fatal(out, diag)
			}
			if rc, _, diag := invoke(t, "", "enable"); rc != 0 || read() != got {
				t.Fatal("repeat enable", diag)
			}
			if rc, _, diag := invoke(t, "", "disable"); rc != 0 || !strings.Contains(read(), "[other]\nkeep = 1\n") || strings.Contains(read(), "cross-ping") {
				t.Fatal("disable", diag)
			}
		})
	}
}
