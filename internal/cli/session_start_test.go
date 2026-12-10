//go:build crossping_test && darwin

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestClaudeSessionStartEntry(t *testing.T) {
	e := testenv.New(t)
	custom := filepath.Join(e.Home, "team")
	if err := os.Mkdir(custom, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if rc, _, diag := invoke(t, "", "enable", "--home", "claude:"+custom, "--home-name", "work"); rc != 0 {
		t.Fatal(diag)
	}
	custom, err := filepath.EvalSymlinks(custom)
	if err != nil {
		t.Fatal(err)
	}
	host := testenv.StartHost(t, e, "claude")
	pid := host.Process.Pid
	args := []string{"HoOk", "--Provider", "claude", "--MANAGED-BY", "cross-ping", "--Agent-Home", custom}
	start := `{"hook_event_name":"SessionStart","session_id":"one","cwd":"/project"}`
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(pid))
	if rc, out, _ := invoke(t, start, args...); rc != 0 || out != "" {
		t.Fatalf("wrong host: %d %q", rc, out)
	}
	if _, exists := store.Read("one"); exists {
		t.Fatal("wrong provider registered")
	}
	t.Setenv("CROSS_PING_AGENT", "claude:"+strconv.Itoa(pid))
	for _, in := range []string{"{", `{"hook_event_name":"PreToolUse","session_id":"one"}`, `{"hook_event_name":"SessionStart","session_id":"../other"}`} {
		if rc, out, _ := invoke(t, in, args...); rc != 0 || out != "" {
			t.Fatalf("invalid event: %d %q", rc, out)
		}
	}
	rc, out, diag := invoke(t, start, args...)
	var payload struct {
		HookSpecificOutput struct{ HookEventName, AdditionalContext string }
	}
	if rc != 0 || diag != "" || json.Unmarshal([]byte(out), &payload) != nil || payload.HookSpecificOutput.HookEventName != "SessionStart" || !strings.Contains(payload.HookSpecificOutput.AdditionalContext, "session_id is one.") {
		t.Fatal(rc, out, diag)
	}
	s, ok := store.Read("one")
	if !ok || s.Provider != "claude" || s.HostPID != pid || s.Cwd != "/project" || s.Status != store.StatusIdle || s.Home != custom || !strings.HasPrefix(s.Name, "work.") {
		t.Fatal(s, ok)
	}
	if rc, _, diag := invoke(t, "", "disable"); rc != 0 {
		t.Fatal(diag)
	}
	if rc, out, _ := invoke(t, strings.Replace(start, "one", "two", 1), args...); rc != 0 || out != "" {
		t.Fatal(rc, out)
	}
	if _, exists := store.Read("two"); exists {
		t.Fatal("registered while disabled")
	}
}

func sessionStartEntry(t *testing.T, provider string) (*testenv.Env, func()) {
	t.Helper()
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	home := e.ClaudeConfigDir
	switch provider {
	case "codex":
		home = e.CodexHome
	case "agy":
		home = filepath.Join(e.Home, ".gemini")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
	}
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	if rc, _, d := invoke(t, "", "enable", "--wake=off"); rc != 0 {
		t.Fatal(d)
	}
	args := []string{"hook", "--provider", provider, "--managed-by", "cross-ping", "--agent-home", home}
	payload := map[string]any{"session_id": "starter", "hook_event_name": "SessionStart", "cwd": e.Root}
	if provider == "agy" {
		args = append(args, "--event", "SessionStart")
		payload = map[string]any{"conversationId": "starter", "workspacePaths": []string{e.Root}}
	}
	host := testenv.StartHost(t, e, provider)
	t.Setenv("CROSS_PING_AGENT", provider+":"+strconv.Itoa(host.Process.Pid))
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	checkIdentity := func() {
		t.Helper()
		if rc, out, d := invoke(t, string(data), args...); rc != 0 || d != "" || !strings.Contains(out, "session_id is starter.") {
			t.Fatal(rc, out, d)
		}
	}
	return e, checkIdentity
}

func TestSessionStartRequestsSlack(t *testing.T) {
	for _, provider := range []string{"claude", "codex", "agy"} {
		t.Run(provider, func(t *testing.T) {
			e, checkIdentity := sessionStartEntry(t, provider)
			t.Setenv("CROSS_PING_SLACK_TEST_CHILD", "1")
			config := filepath.Join(e.CrossPingHome, "slack.json")
			for _, contents := range []string{"", "{", `{"enabled":false}`} {
				if contents != "" {
					if err := os.WriteFile(config, []byte(contents), 0600); err != nil {
						t.Fatal(err)
					}
				}
				checkIdentity()
				if _, err := os.Stat(filepath.Join(e.CrossPingHome, "var", "slack")); !os.IsNotExist(err) {
					t.Fatalf("unexpected Slack runtime: %v", err)
				}
			}
			if err := os.WriteFile(config, []byte(`{"enabled":true}`), 0600); err != nil {
				t.Fatal(err)
			}
			checkIdentity()
			log := filepath.Join(e.CrossPingHome, "var", "slack", "adapter.log")
			if !testenv.Eventually(5*time.Second, func() bool {
				data, err := os.ReadFile(log)
				return err == nil && strings.Contains(string(data), "Configure a discovery channel")
			}) {
				t.Fatal("detached check did not report invalid enabled configuration")
			}
			cfg := `{"enabled":true,"discovery":{"channel":"C123"},"app_token":"xapp-local","bot_token":"xoxb-local"}`
			if err := os.WriteFile(config, []byte(cfg), 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { stopSlackWorker(t) })
			checkIdentity()
			if !testenv.Eventually(5*time.Second, func() bool {
				rc, out, _ := invoke(t, "", "slack", "status")
				return rc == 0 && strings.Contains(out, "(pid ")
			}) {
				t.Fatal("enabled worker did not start")
			}
		})
	}
}

func TestSessionStartAttachmentRetention(t *testing.T) {
	for _, provider := range []string{"claude", "codex", "agy"} {
		t.Run(provider, func(t *testing.T) {
			e, start := sessionStartEntry(t, provider)
			now := time.Now()
			old := now.Add(-49 * time.Hour)
			for _, id := range []string{"mkept", "s" + strings.Repeat("b", 40)} {
				if err := store.CreateReceipt(store.Receipt{ID: id, Status: store.Delivered, CreatedAt: now.UnixMilli()}); err != nil {
					t.Fatal(err)
				}
			}
			out := filepath.Join(e.StateDir, "attachments")
			in := filepath.Join(e.CrossPingHome, "var", "attachments")
			files := []struct {
				batch, slot string
				modified    time.Time
				keep        bool
			}{
				{filepath.Join(out, "morphan"), "0", old, false},
				{filepath.Join(out, "mkept"), "0", old, true},
				{filepath.Join(out, "mnew"), "0", now, true},
				{filepath.Join(in, old.Format(time.DateOnly), "s"+strings.Repeat("a", 40)), "F1", old, false},
				{filepath.Join(in, old.Format(time.DateOnly), "s"+strings.Repeat("b", 40)), "F2", old, true},
				{filepath.Join(in, now.Format(time.DateOnly), "s"+strings.Repeat("c", 40)), "F3", now, true},
			}
			for _, f := range files {
				dir := filepath.Join(f.batch, f.slot)
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "report.txt"), []byte("report"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(f.batch, f.modified, f.modified); err != nil {
					t.Fatal(err)
				}
			}
			start()
			for _, f := range files {
				if !f.keep {
					if _, err := os.Stat(f.batch); !os.IsNotExist(err) {
						t.Errorf("old orphan %s: %v", f.batch, err)
					}
					continue
				}
				if data, err := os.ReadFile(filepath.Join(f.batch, f.slot, "report.txt")); err != nil || string(data) != "report" {
					t.Errorf("retained batch %s: %q, %v", f.batch, data, err)
				}
			}
		})
	}
}
