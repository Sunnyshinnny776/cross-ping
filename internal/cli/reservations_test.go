//go:build darwin && crossping_test

package cli

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestLocalReservationGuard(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	run := func(payload any, args ...string) string {
		t.Helper()
		input, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		rc, out, diag := invoke(t, string(input), args...)
		if rc != 0 || diag != "" {
			t.Fatalf("%s: %d %s %s", args, rc, out, diag)
		}
		return out
	}
	run(nil, "enable", "--wake=off", "--edit-guard=on")
	first, second := filepath.Join(e.Root, "repo"), filepath.Join(e.Root, "linked")
	for _, args := range [][]string{
		{"init", "-q", first},
		{"-C", first, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base", "--allow-empty"},
		{"-C", first, "worktree", "add", "-q", "--detach", second},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}

	type session struct{ id, provider, home, host string }
	owner := session{"holder", "claude", e.ClaudeConfigDir, ""}
	editor := session{"editor", "codex", e.CodexHome, ""}
	hook := func(s session, event string, payload map[string]any) string {
		t.Helper()
		t.Setenv("CROSS_PING_AGENT", s.host)
		payload["session_id"], payload["hook_event_name"] = s.id, event
		return run(payload, "hook", "--provider", s.provider, "--managed-by", "cross-ping", "--agent-home", s.home)
	}
	for _, s := range []*session{&owner, &editor} {
		canonical, err := filepath.EvalSymlinks(s.home)
		if err != nil {
			t.Fatal(err)
		}
		s.home = canonical
		s.host = s.provider + ":" + strconv.Itoa(testenv.StartHost(t, e, s.provider).Process.Pid)
		t.Setenv("CROSS_PING_NAME", s.id)
		if text := hook(*s, "SessionStart", map[string]any{"cwd": first}); !strings.Contains(text, s.id) {
			t.Fatal(text)
		}
	}
	tool := func(s session, name string, args map[string]any, want string) {
		t.Helper()
		t.Setenv("CROSS_PING_AGENT", s.host)
		args["session_id"] = s.id
		out := run(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}, "mcp")
		var reply struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || reply.Result.IsError || len(reply.Result.Content) != 1 || !strings.Contains(reply.Result.Content[0].Text, want) {
			t.Fatalf("%s: expected %q in a successful result, got %s", name, want, out)
		}
	}
	check := func(s session, cwd, toolName string, input any, want ...string) {
		t.Helper()
		out := hook(s, "PreToolUse", map[string]any{"cwd": cwd, "tool_name": toolName, "tool_input": input, "transcript_path": nil})
		if len(want) == 0 {
			if out != "" {
				t.Fatalf("unexpected denial: %s", out)
			}
			return
		}
		var reply struct {
			HookSpecificOutput struct{ HookEventName, PermissionDecision, PermissionDecisionReason string }
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil {
			t.Fatal(out, err)
		}
		r := reply.HookSpecificOutput
		if r.HookEventName != "PreToolUse" || r.PermissionDecision != "deny" {
			t.Fatal(out)
		}
		for _, text := range want {
			if !strings.Contains(r.PermissionDecisionReason, text) {
				t.Fatalf("missing %q in %s", text, out)
			}
		}
	}
	reserve := map[string]any{"paths": []string{"src/**"}, "reason": "updating parser"}
	tool(owner, "reserve_files", reserve, "Reserved 1")
	tool(editor, "list_reservations", map[string]any{"path": "src/x.go"}, "updating parser")
	tool(editor, "list_agents", map[string]any{}, "1 reserved")
	edit := map[string]any{"file_path": "src/x.go"}
	check(owner, first, "Edit", edit)
	check(editor, second, "Write", edit)
	check(editor, first, "Write", map[string]any{"file_path": "other", "text": "*** Delete File: src/x.go"})

	run(nil, "configure", "--edit-guard", "off")
	run(nil, "enable")
	if store.CurrentOptions().EditGuard {
		t.Fatal("enable lost saved guard setting")
	}
	check(editor, first, "Write", edit)
	run(nil, "configure", "--edit-guard=on")
	patch := "*** Begin Patch\n*** Update File: src/old.go\n*** Move to: src/new.go\n*** End Patch"
	check(editor, "", "apply_patch", patch, "src/old.go", "src/new.go", "holder [", "updating parser", "send_message", "retry")
	check(editor, "", "apply_patch", patch)
	check(editor, first, "Write", edit)
	if s, _ := store.Read(editor.id); s.Status != store.StatusIdle || s.Cwd != first {
		t.Fatal(s)
	}
	tool(owner, "reserve_files", reserve, "Reserved 1")
	check(editor, first, "Write", edit)

	transient := editor
	transient.id = "transient"
	check(transient, first, "apply_patch", patch, "src/old.go", "updating parser")
	check(transient, first, "apply_patch", patch)
	if _, exists := store.Read(transient.id); exists {
		t.Fatal("guard registered transient Codex thread")
	}
	tool(editor, "reserve_files", map[string]any{"paths": []string{"src/x.go"}}, "Overlap:")
	tool(editor, "release_files", map[string]any{"paths": []string{}}, "Nothing to release.")
	check(owner, first, "Edit", edit, "editor [", "src/x.go")
	check(owner, first, "Edit", edit)
	tool(editor, "release_files", map[string]any{}, "Released 1")
	hook(owner, "SessionEnd", map[string]any{})
	tool(editor, "list_reservations", map[string]any{}, "No file reservations")
}
