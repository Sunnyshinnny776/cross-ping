package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestWakeConfiguration(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX hook renderer")
	}
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if rc, _, _ := invoke(t, "", "configure", "--wake=on"); rc != 1 || store.Enabled() {
		t.Fatal("configured while disabled")
	}
	for _, tc := range []struct {
		args []string
		wake bool
	}{
		{[]string{"enable"}, true},
		{[]string{"ConFiGuRe", "--WaKe", "off"}, false},
		{[]string{"enable"}, false}, // a later enable keeps --wake=off
		{[]string{"EnAbLe", "--WAKE=on"}, true},
		{[]string{"configure"}, true},
		{[]string{"configure", "--wake=on"}, true},
	} {
		if rc, o, d := invoke(t, "", tc.args...); rc != 0 {
			t.Fatal(tc.args, o, d)
		}
		if store.CurrentOptions().Wake != tc.wake {
			t.Fatal(tc.args, store.CurrentOptions())
		}
		for _, pair := range []struct{ provider, path string }{{"claude", filepath.Join(e.ClaudeConfigDir, "settings.json")}, {"codex", filepath.Join(e.CodexHome, "hooks.json")}} {
			raw, err := os.ReadFile(pair.path)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Hooks map[string][]struct {
					Hooks []struct {
						Command     string
						AsyncRewake bool
						Timeout     int
					}
				}
			}
			if err = json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if len(doc.Hooks) != 5 {
				t.Fatal(doc)
			}
			for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop", "SessionEnd", "PreToolUse"} {
				hooks, watches := 0, 0
				for _, group := range doc.Hooks[event] {
					for _, h := range group.Hooks {
						switch {
						case strings.Contains(h.Command, " watch --provider claude ") && h.AsyncRewake && h.Timeout == 86400:
							watches++
						case strings.Contains(h.Command, " hook --provider "+pair.provider+" ") && !h.AsyncRewake && h.Timeout == 10:
							hooks++
						default:
							t.Fatal("unexpected handler", h)
						}
					}
				}
				want := 0
				if tc.wake && pair.provider == "claude" && (event == "SessionStart" || event == "Stop") {
					want = 1
				}
				if hooks != 1 || watches != want {
					t.Fatalf("%v %s %s: synchronous=%d watcher=%d", tc.args, pair.provider, event, hooks, watches)
				}
			}
		}
	}
	for _, args := range [][]string{{"enable", "--wake"}, {"configure", "--wake=maybe"}, {"configure", "--wake=off", "--wake=on"}, {"disable", "--wake=off"}} {
		if rc, _, _ := invoke(t, "", args...); rc != 2 || !store.CurrentOptions().Wake {
			t.Fatal(args, rc)
		}
	}
	if rc, _, d := invoke(t, "", "disable"); rc != 0 || store.Enabled() {
		t.Fatal(d)
	}
	for _, file := range []string{filepath.Join(e.ClaudeConfigDir, "settings.json"), filepath.Join(e.CodexHome, "hooks.json")} {
		raw, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) && strings.HasSuffix(file, "hooks.json") {
			continue // an emptied hooks file is removed
		}
		if err != nil || strings.Contains(string(raw), "--managed-by") {
			t.Fatal(err, string(raw))
		}
	}
}

// Record only the --message argument after checking the target thread and home.
func installShortWakeRecorder(t *testing.T, e *testenv.Env, thread, home string) string {
	t.Helper()
	log := filepath.Join(e.Root, "queue.log")
	t.Setenv("TARGET_THREAD", thread)
	t.Setenv("TARGET_HOME", home)
	t.Setenv("QUEUE_LOG", log)
	t.Setenv("CROSS_PING_CODEX_BIN", testenv.Script(t, "", "codex", `
[ "$#" = 5 ] && [ "$1" = queue ] && [ "$2" = --thread ] && [ "$3" = "$TARGET_THREAD" ] && [ "$4" = --message ] && [ "$CODEX_HOME" = "$TARGET_HOME" ] || exit 1
printf '%s\n' "$5" >> "$QUEUE_LOG"
echo "Queued message example for thread $3."
`))
	return log
}

func TestWakeCLISelectsCodexQueue(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	target := filepath.Join(e.Root, "beta-home")
	log := installShortWakeRecorder(t, e, "beta", target)
	if rc, _, d := invoke(t, "", "enable", "--wake=off"); rc != 0 {
		t.Fatal(d)
	}
	for _, s := range []store.Registration{{ID: "alpha", Provider: "claude", Status: store.StatusIdle}, {ID: "beta", Provider: "codex", Home: target, Status: store.StatusIdle}} {
		if _, err := store.Upsert(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, on := range []bool{false, true} {
		if on {
			if rc, _, d := invoke(t, "", "configure", "--wake=on"); rc != 0 {
				t.Fatal(d)
			}
		}
		rc, out, d := invoke(t, "", "send", "--from", "alpha", "beta", "hi")
		if rc != 0 {
			t.Fatal(out, d)
		}
		_, id, _ := strings.Cut(out, "Message id: ")
		r, ok, err := store.ReadReceipt(strings.TrimSpace(id))
		if err != nil || !ok || r.Transport == nil {
			t.Fatal(r, err)
		}
		if !on {
			if !r.NoWake || r.WakeRequested || r.WakeRef != "" || r.Status != store.Pending || r.Transport.Kind != store.TransportInbox {
				t.Fatal(r)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatal(err)
			}
		} else {
			if r.Status != store.Pending || r.NoWake || !r.WakeRequested || r.WakeRef != "example" || r.Transport.Kind != store.TransportInbox || store.PendingCount("beta") != 2 {
				t.Fatal(r)
			}
			data, err := os.ReadFile(log)
			if err != nil || string(data) != core.CodexWakeText(core.Message{From: r.From, Summary: "hi"})+"\n" || r.Summary != "hi" {
				t.Fatal(string(data), err)
			}
		}
	}
}
