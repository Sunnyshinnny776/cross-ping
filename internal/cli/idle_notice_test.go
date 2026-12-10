//go:build darwin && crossping_test

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestLocalIdleSubscriptionEntries(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if rc, out, d := invoke(t, "", "enable", "--wake=off"); rc != 0 {
		t.Fatal(out, d)
	}
	host := testenv.StartHost(t, e, "codex")
	pid := host.Process.Pid
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(pid))
	if _, err := store.Upsert(store.Registration{ID: "sender", Provider: "codex", HostPID: pid, Home: e.CodexHome}); err != nil {
		t.Fatal(err)
	}
	target, err := store.Upsert(store.Registration{ID: "target", Provider: "claude", Status: store.StatusIdle})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, tc := range []struct {
		id                  string
		notify              any
		failure, subscribed bool
	}{
		{"sender", nil, false, false}, {"sender", false, false, false}, {"unrelated", true, true, false},
		{"sender", "true", true, false}, {"sender", true, false, true}, {"sender", true, false, true},
	} {
		args := map[string]any{"session_id": tc.id, "to": "target", "message": "progress report", "summary": "Progress"}
		if tc.notify != nil {
			args["notify_when_idle"] = tc.notify
		}
		wire, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "send_message", "arguments": args}})
		rc, out, d := invoke(t, string(wire), "mcp")
		var reply struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if rc != 0 || d != "" || json.Unmarshal([]byte(out), &reply) != nil || len(reply.Result.Content) != 1 || reply.Result.IsError != tc.failure {
			t.Fatal(tc, out, d)
		}
		if strings.Contains(reply.Result.Content[0].Text, "Subscribed to the recipient") != tc.subscribed || store.HasIdleSubscriptions("target") != tc.subscribed {
			t.Fatal(tc, out)
		}
		if !tc.failure {
			count++
		}
		if store.PendingCount("target") != count {
			t.Fatal("invalid call enqueued a message")
		}
	}

	// Duplicate workers may race after two valid Stop events; they share the
	// persistent take operation. Run both via the ordinary command dispatcher.
	type result struct {
		rc        int
		out, diag string
	}
	ch := make(chan result, 2)
	for range 2 {
		go func() {
			var out, diag bytes.Buffer
			rc := Run(t.Context(), "test", []string{"notify-idle", "target"}, strings.NewReader(""), &out, &diag)
			ch <- result{rc, out.String(), diag.String()}
		}()
	}
	for range 2 {
		if got := <-ch; got != (result{}) {
			t.Fatal(got)
		}
	}
	if store.PendingCount("sender") != 1 || store.HasIdleSubscriptions("target") || store.HasIdleSubscriptions("sender") {
		t.Fatal("expected one system notice and no subscriptions")
	}
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"check_inbox","arguments":{"session_id":"sender"}}}`
	rc, out, d := invoke(t, req, "mcp")
	if rc != 0 || d != "" || strings.Count(out, core.IdleNotice(target)) != 1 || !strings.Contains(out, "from=cross-ping") || strings.Contains(out, "Reply:") {
		t.Fatal(rc, out, d)
	}
	if rc, out, _ = invoke(t, req, "mcp"); rc != 0 || !strings.Contains(out, "No new messages") {
		t.Fatal(rc, out)
	}
	// A subscription write can fail while the original message is still delivered.
	// The tool must return the core error and receipt ID, without promising a notice.
	if _, err := store.Upsert(store.Registration{ID: "failsub", Provider: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.StateDir, "subscriptions", "failsub"), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	req = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_message","arguments":{"session_id":"sender","to":"failsub","message":"original","summary":"Progress","notify_when_idle":true}}}`
	rc, out, d = invoke(t, req, "mcp")
	claim, msgs, err := store.ClaimInbox("failsub")
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Abort()
	if len(msgs) != 1 || rc != 0 || d != "" || !strings.Contains(out, `"isError":true`) || !strings.Contains(out, msgs[0].ID) || !strings.Contains(out, "couldn't save the idle notification subscription") || strings.Contains(out, "Subscribed to the recipient") {
		t.Fatalf("send result %q, messages %+v", out, msgs)
	}
	for _, args := range [][]string{{"notify-idle"}, {"notify-idle", "../x"}, {"notify-idle", "target", "other"}} {
		if rc, _, d := invoke(t, "", args...); rc != 2 || !strings.Contains(d, "Usage:") {
			t.Fatal(args, rc, d)
		}
	}
}
