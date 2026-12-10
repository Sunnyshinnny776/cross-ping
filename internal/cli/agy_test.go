//go:build darwin && crossping_test

package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestAgyIdentityAndInvocation(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	h, err := filepath.EvalSymlinks(e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if rc, _, d := invoke(t, "", "enable", "--home", "agy:"+h); rc != 0 {
		t.Fatal(d)
	}
	// The already-running test process supplies a live PID without an agy executable.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	host := "agy:" + strconv.Itoa(os.Getpid())
	t.Setenv("CROSS_PING_AGENT", host)
	hook := func(event, id string, out io.Writer) string {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"conversationId": id, "workspacePaths": []string{e.Home}, "cwd": e.Root})
		var d bytes.Buffer
		rc := Run(t.Context(), "test", []string{"hook", "--provider", "agy", "--managed-by", "cross-ping", "--agent-home", h, "--event", event}, bytes.NewReader(data), out, &d)
		if rc != 0 {
			t.Fatalf("%d: %s", rc, &d)
		}
		return d.String()
	}
	type step struct {
		SystemMessage *struct{ SystemMessage string }
		UserMessage   string
	}
	response := func(event, id string) []step {
		t.Helper()
		var out bytes.Buffer
		if d := hook(event, id, &out); d != "" {
			t.Fatal(d)
		}
		var r struct{ InjectSteps []step }
		if out.Len() > 0 {
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(out.String(), err)
			}
		}
		return r.InjectSteps
	}
	if _, err := store.Upsert(store.Registration{ID: "claude-session", Provider: "claude", Cwd: e.Home}); err != nil {
		t.Fatal(err)
	}
	if steps := response("SessionStart", "claude-session"); len(steps) != 0 {
		t.Fatal(steps)
	}
	if known, _ := store.Read("claude-session"); known.Provider != "claude" {
		t.Fatal(known)
	}
	if steps := response("SessionStart", "../unsafe"); len(steps) != 0 {
		t.Fatal(steps)
	}
	const one, two = "agy-one", "agy-two"
	for _, tc := range []struct{ event, id string }{{"SessionStart", one}, {"PreInvocation", two}} {
		steps := response(tc.event, tc.id)
		if len(steps) != 1 || steps[0].SystemMessage == nil || !strings.Contains(steps[0].SystemMessage.SystemMessage, tc.id) {
			t.Fatal(steps)
		}
		if strings.Count(steps[0].SystemMessage.SystemMessage, core.UserUpdateGuidance) != 1 {
			t.Errorf("%s identity lacks the notice guidance", tc.event)
		}
		s, ok := store.Read(tc.id)
		if !strings.Contains(steps[0].SystemMessage.SystemMessage, "Your notice label is "+core.NoticeLabel(core.LocalParty(s))+". Your reply address is "+s.Address()+".") {
			t.Fatal(steps[0].SystemMessage)
		}
		if !ok || s.Provider != "agy" || s.HostPID != os.Getpid() || s.Cwd != e.Home || s.Home != h {
			t.Fatal(s)
		}
	}
	tool := func(name string, root any, args map[string]any, failed bool) string {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args, "_meta": map[string]any{"antigravity.google/root_conversation_id": root}}})
		rc, out, d := invoke(t, string(data), "mcp", "--provider", "agy")
		var r struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil || rc != 0 || d != "" || len(r.Result.Content) != 1 || r.Result.IsError != failed {
			t.Fatal(out, d, err)
		}
		return r.Result.Content[0].Text
	}
	tool("set_name", one, map[string]any{"name": "first"}, false)
	tool("set_name", two, map[string]any{"name": "second"}, false)
	tool("set_name", one, map[string]any{"session_id": two, "name": "wrong"}, true)
	tool("set_name", "../bad", map[string]any{"name": "wrong"}, true)
	tool("set_name", "missing", map[string]any{"name": "wrong"}, true)
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(os.Getpid()))
	tool("list_agents", one, map[string]any{}, true)
	if steps := response("SessionStart", "wrong-host"); len(steps) != 0 {
		t.Fatal(steps)
	}
	if _, ok := store.Read("wrong-host"); ok {
		t.Fatal("registered foreign host")
	}
	t.Setenv("CROSS_PING_AGENT", host)
	rejected := tool("send_message", two, map[string]any{"to": "second", "message": "private", "summary": "Rejected self-send"}, true)
	if strings.Contains(rejected, "> **Cross Ping 发送提醒**") || !strings.Contains(rejected, "can't message yourself") {
		t.Fatal(rejected)
	}
	send := func(body string) string {
		t.Helper()
		text := tool("send_message", two, map[string]any{"to": "first", "message": body, "summary": "Conversation update"}, false)
		_, mid, ok := strings.Cut(text, "Message id: ")
		recipient, _ := store.Read(one)
		want := "> **Cross Ping 发送提醒** · " + core.NoticeLabel(core.LocalParty(recipient)) + ": Conversation update · 等待对方查看"
		found := 0
		for _, line := range strings.Split(text, "\n") {
			if line == want {
				found++
			}
		}
		if found != 1 || !strings.Contains(text, "Recipient address: "+recipient.Address()) || !store.ValidMessageID(mid) {
			t.Errorf("expected a copyable notice and separate tool details: %s", text)
		}
		if !ok || mid == "" {
			t.Fatal(text)
		}
		return mid
	}
	mid := send("first message")
	if d := hook("PreInvocation", one, shortOutput{}); d == "" {
		t.Fatal("lost short-write error")
	}
	r, ok, err := store.ReadReceipt(mid)
	if err != nil || !ok || r.Status != store.Pending {
		t.Fatal(r, err)
	}
	steps := response("PreInvocation", one)
	sender, _ := store.Read(two)
	// After the session-start guidance, a delivery carries only the short reminder, in its own
	// system step; the envelope, carrying peer text, stays user input.
	if len(steps) != 2 || steps[0].SystemMessage == nil || steps[0].SystemMessage.SystemMessage != core.NoticeReminder || steps[0].UserMessage != "" ||
		steps[1].SystemMessage != nil || strings.Contains(steps[1].UserMessage, core.UserUpdateGuidance) || strings.Contains(steps[1].UserMessage, core.NoticeReminder) {
		t.Fatal(steps)
	}
	if !strings.Contains(steps[1].UserMessage, "Display name for notices: "+core.NoticeLabel(core.LocalParty(sender))) || !strings.Contains(steps[1].UserMessage, sender.Address()) || !strings.Contains(steps[1].UserMessage, "Conversation update") || !strings.Contains(steps[1].UserMessage, mid) || !strings.Contains(steps[1].UserMessage, "first message") {
		t.Fatal(steps)
	}
	r, ok, err = store.ReadReceipt(mid)
	if err != nil || !ok || r.Status != store.Delivered || r.Transport == nil || r.Transport.Kind != store.TransportAgyHook {
		t.Fatal(r, err)
	}
	if steps = response("PreInvocation", one); len(steps) != 0 {
		t.Fatal(steps)
	}
	if rc, _, d := invoke(t, "", "configure", "--wake=off"); rc != 0 {
		t.Fatal(d)
	}
	mid = send("during busy turn")
	if steps = response("PreInvocation", one); len(steps) != 0 {
		t.Fatal(steps)
	}
	if s, _ := store.Read(one); s.Status != store.StatusBusy || s.Name != "first" {
		t.Fatal(s)
	}
	if steps := response("Stop", one); len(steps) != 0 {
		t.Fatal(steps)
	}
	if steps = response("PreInvocation", one); len(steps) != 2 || !strings.Contains(steps[1].UserMessage, mid) {
		t.Fatal(steps)
	}
}
