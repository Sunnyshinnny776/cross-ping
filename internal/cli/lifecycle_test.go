//go:build darwin && crossping_test

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

type shortOutput struct{}

func (shortOutput) Write(p []byte) (int, error) { return len(p) / 2, nil }

type failingFlush struct {
	bytes.Buffer
	flushed bool
}

func (w *failingFlush) Flush() error { w.flushed = true; return errors.New("test flush failure") }

func TestLocalPromptDelivery(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if rc, out, d := invoke(t, "", "enable", "--wake=off"); rc != 0 || !strings.Contains(out, "/hooks") {
		t.Fatal(rc, out, d)
	}
	type session struct {
		id, provider, home string
		pid                int
	}
	both := []session{{id: "one", provider: "claude", home: e.ClaudeConfigDir}, {id: "two", provider: "codex", home: e.CodexHome}}
	for i, x := range both {
		h, err := filepath.EvalSymlinks(x.home)
		if err != nil {
			t.Fatal(err)
		}
		both[i].home = h
		both[i].pid = testenv.StartHost(t, e, x.provider).Process.Pid
	}
	run := func(s session, event string, transcript any, out io.Writer) string {
		t.Helper()
		t.Setenv("CROSS_PING_AGENT", s.provider+":"+strconv.Itoa(s.pid))
		payload := map[string]any{"hook_event_name": event, "session_id": s.id, "cwd": e.Home}
		if transcript != "absent" {
			payload["transcript_path"] = transcript
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var diag bytes.Buffer
		rc := Run(t.Context(), "test", []string{"hook", "--provider", s.provider, "--managed-by", "cross-ping", "--agent-home", s.home}, bytes.NewReader(data), out, &diag)
		if rc != 0 {
			t.Fatalf("hook exited %d: %s", rc, &diag)
		}
		return diag.String()
	}
	event := func(s session, name string) string {
		t.Helper()
		var out bytes.Buffer
		if diag := run(s, name, "absent", &out); diag != "" {
			t.Fatal(diag)
		}
		if name == "Stop" || name == "SessionEnd" {
			if out.Len() != 0 {
				t.Fatal(out.String())
			}
			return ""
		}
		var v struct {
			HookSpecificOutput struct{ HookEventName, AdditionalContext string }
		}
		if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.HookSpecificOutput.HookEventName != name || !strings.Contains(v.HookSpecificOutput.AdditionalContext, "session_id is "+s.id+".") {
			t.Fatalf("%s: %v, %q", name, err, &out)
		}
		return v.HookSpecificOutput.AdditionalContext
	}
	var empty bytes.Buffer
	run(both[1], "SessionStart", nil, &empty)
	if _, ok := store.Read(both[1].id); ok || empty.Len() > 0 {
		t.Fatal("temporary Codex session registered")
	}
	for _, s := range both {
		t.Setenv("CROSS_PING_NAME", "long-custom-address-for-"+s.id)
		ctx := event(s, "SessionStart")
		registered, ok := store.Read(s.id)
		if !ok || !strings.Contains(ctx, "Your notice label is "+core.NoticeLabel(core.LocalParty(registered))+". Your reply address is "+registered.Address()+".") {
			t.Fatal(ctx, registered)
		}
		// Every SessionStart, including a repeat after resume or compaction, carries the full
		// notice guidance once; deliveries later carry only the reminder.
		if again := event(s, "SessionStart"); strings.Count(ctx, core.UserUpdateGuidance) != 1 || strings.Count(again, core.UserUpdateGuidance) != 1 || strings.Contains(ctx+again, core.NoticeReminder) {
			t.Fatal(ctx, again)
		}
	}
	if rc, out, d := invoke(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents","arguments":{"session_id":"one"}}}`, "mcp"); rc != 0 || !strings.Contains(out, "Invalid session_id") || !strings.Contains(out, `"isError":true`) {
		t.Fatal(out, d)
	}
	const topic = "Registry change ready for review"
	send := func(from, to session, body string) string {
		t.Helper()
		rc, out, d := invoke(t, "", "send", "--from", from.id, "--summary", topic, to.id, body)
		_, id, _ := strings.Cut(out, "Message id: ")
		id = strings.TrimSpace(id)
		registered, _ := store.Read(to.id)
		want := "Recipient address: " + registered.Address() + "\nOutgoing summary for " + core.NoticeLabel(core.LocalParty(registered)) + ": " + topic
		if rc != 0 || !store.ValidMessageID(id) || !strings.Contains(out, want) || strings.Contains(out, body) {
			t.Fatal(rc, out, d)
		}
		return id
	}
	for i := range both {
		from, to := both[i], both[1-i]
		body := "private body " + from.id
		id := send(from, to, body)
		if rc, out, d := invoke(t, "", "status"); rc != 0 || strings.Contains(out, body) || !strings.Contains(out, id) || !strings.Contains(out, "pending=1") {
			t.Fatal(rc, out, d)
		}
		failed := &failingFlush{}
		for _, writer := range []io.Writer{shortOutput{}, failed} {
			if diag := run(to, "UserPromptSubmit", "absent", writer); diag == "" {
				t.Fatal("failed output had no diagnostic")
			}
			r, ok, err := store.ReadReceipt(id)
			if err != nil || !ok || r.Status != store.Pending || store.PendingCount(to.id) != 1 {
				t.Fatal(id, r, err)
			}
		}
		if !failed.flushed || !strings.Contains(failed.String(), id) {
			t.Fatal("claim did not reach flush")
		}
		got := event(to, "UserPromptSubmit")
		if strings.Count(got, core.NoticeReminder) != 1 || strings.Contains(got, core.UserUpdateGuidance) || !strings.Contains(got, "id="+id) || !strings.HasSuffix(got, body) || !strings.Contains(got, topic) || strings.Contains(got, "without a second receive notice") {
			t.Fatal(got)
		}
		sender, _ := store.Read(from.id)
		if !strings.Contains(got, "Display name for notices: "+core.NoticeLabel(core.LocalParty(sender))) || !strings.Contains(got, fmt.Sprintf("Reply: send_message(to=%q)", sender.Address())) || strings.Contains(got, "Your notice label is") {
			t.Fatal(got)
		}
		r, ok, err := store.ReadReceipt(id)
		if !ok || err != nil || r.Status != store.Delivered || r.Transport == nil || r.Transport.Kind != store.TransportPromptInject {
			t.Fatal(r, err)
		}
		if got := event(to, "UserPromptSubmit"); strings.Contains(got, id) || strings.Contains(got, body) || strings.Contains(got, core.UserUpdateGuidance) || strings.Contains(got, core.NoticeReminder) {
			t.Fatal("replayed after confirmation")
		}
		if s, ok := store.Read(to.id); !ok || s.Status != store.StatusBusy {
			t.Fatal(s)
		}
		event(to, "Stop")
		if s, ok := store.Read(to.id); !ok || s.Status != store.StatusIdle {
			t.Fatal(s)
		}
	}
	last := send(both[0], both[1], "on exit")
	empty.Reset()
	if diag := run(both[1], "SessionEnd", nil, &empty); diag != "" || empty.Len() != 0 {
		t.Fatal(diag)
	}
	if _, ok := store.Read(both[1].id); ok {
		t.Fatal("ended Codex still registered")
	}
	if r, ok, err := store.ReadReceipt(last); err != nil || !ok || r.Status != store.Undeliverable || r.ReasonCode != store.ReasonTargetEnded {
		t.Fatal(r, err)
	}
	event(both[0], "SessionEnd")
	if rc, _, diag := invoke(t, "", "disable"); rc != 0 {
		t.Fatal(diag)
	}
	// Claude's settings.json is a general settings file; a hooks file left empty is removed.
	if b, err := os.ReadFile(filepath.Join(e.ClaudeConfigDir, "settings.json")); err != nil || string(bytes.TrimSpace(b)) != "{}" {
		t.Fatal(string(b), err)
	}
	if _, err := os.Lstat(filepath.Join(e.CodexHome, "hooks.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty Codex hooks.json left behind:", err)
	}
}

// A prompt hook that is past the host's timeout leaves the messages it claimed pending
// instead of confirming a delivery the host already discarded.
func TestPromptHookPastDeadlineLeavesMessagesPending(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if rc, out, d := invoke(t, "", "enable", "--wake=off"); rc != 0 {
		t.Fatal(rc, out, d)
	}
	for _, provider := range []string{"claude", "codex"} {
		home := e.ClaudeConfigDir
		if provider == "codex" {
			home = e.CodexHome
		}
		home, err := filepath.EvalSymlinks(home)
		if err != nil {
			t.Fatal(err)
		}
		pid := testenv.StartHost(t, e, provider).Process.Pid
		id := "late-" + provider
		hook := func(event string) string {
			t.Helper()
			t.Setenv("CROSS_PING_AGENT", provider+":"+strconv.Itoa(pid))
			data, err := json.Marshal(map[string]any{"hook_event_name": event, "session_id": id, "cwd": e.Home, "transcript_path": "t", "prompt": "next"})
			if err != nil {
				t.Fatal(err)
			}
			var out, diag bytes.Buffer
			if rc := Run(t.Context(), "test", []string{"hook", "--provider", provider, "--managed-by", "cross-ping", "--agent-home", home}, bytes.NewReader(data), &out, &diag); rc != 0 || diag.Len() != 0 {
				t.Fatal(rc, diag.String())
			}
			return out.String()
		}
		hook("SessionStart")
		if _, err := store.Upsert(store.Registration{ID: "sender-" + provider, Provider: provider, HostPID: pid, Cwd: e.Home, Home: home, Status: store.StatusIdle}); err != nil {
			t.Fatal(err)
		}
		rc, out, d := invoke(t, "", "send", "--from", "sender-"+provider, "--summary", "late hook", id, "late body "+provider)
		_, msg, _ := strings.Cut(out, "Message id: ")
		msg = strings.TrimSpace(msg)
		if rc != 0 || !store.ValidMessageID(msg) {
			t.Fatal(rc, out, d)
		}
		t.Setenv("CROSS_PING_HOOK_SPAWNED_MS", strconv.FormatInt(time.Now().Add(-setup.HookTimeout).UnixMilli(), 10))
		late := hook("UserPromptSubmit")
		if !strings.Contains(late, "session_id is "+id+".") || strings.Contains(late, msg) || strings.Contains(late, "late body") || strings.Contains(late, core.NoticeReminder) {
			t.Fatal(late)
		}
		if r, ok, err := store.ReadReceipt(msg); err != nil || !ok || r.Status != store.Pending || store.PendingCount(id) != 1 {
			t.Fatal(r, err, store.PendingCount(id))
		}
		t.Setenv("CROSS_PING_HOOK_SPAWNED_MS", "")
		if got := hook("UserPromptSubmit"); !strings.Contains(got, "id="+msg) || !strings.Contains(got, "late body "+provider) {
			t.Fatal(got)
		}
		if r, ok, err := store.ReadReceipt(msg); err != nil || !ok || r.Status != store.Delivered || store.PendingCount(id) != 0 {
			t.Fatal(r, err)
		}
		// The deadline follows the timeout written in the hooks file (30 s for Codex on Windows).
		file := filepath.Join(home, map[string]string{"claude": "settings.json", "codex": "hooks.json"}[provider])
		raw, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(raw), `"timeout": 10`) {
			t.Fatal(string(raw), err)
		}
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(raw), `"timeout": 10`, `"timeout": 30`)), 0o600); err != nil {
			t.Fatal(err)
		}
		_, out, _ = invoke(t, "", "send", "--from", "sender-"+provider, "--summary", "slow launcher", id, "slow body")
		_, msg, _ = strings.Cut(out, "Message id: ")
		msg = strings.TrimSpace(msg)
		t.Setenv("CROSS_PING_HOOK_SPAWNED_MS", strconv.FormatInt(time.Now().Add(-15*time.Second).UnixMilli(), 10))
		if got := hook("UserPromptSubmit"); !strings.Contains(got, "id="+msg) {
			t.Fatal("not delivered within the written 30 s timeout:", got)
		}
		t.Setenv("CROSS_PING_HOOK_SPAWNED_MS", "")
	}
}

func TestNoticeLabelDirectoryAndSend(t *testing.T) {
	e := testenv.New(t)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	host := testenv.StartHost(t, e, "codex")
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(host.Process.Pid))
	register := func(id string) store.Session {
		t.Helper()
		s, err := store.Upsert(store.Registration{ID: id, Provider: "codex", HostPID: host.Process.Pid, Cwd: e.Root, Home: e.CodexHome, Status: store.StatusIdle, PreferredName: "long-routing-address-" + id})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	me, peer := register("self"), register("peer")
	tool := func(name string, args map[string]any, wantError bool) string {
		t.Helper()
		args["session_id"] = me.Session
		wire, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		rc, out, diag := invoke(t, string(wire), "mcp")
		var reply struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || rc != 0 || diag != "" || reply.Result.IsError != wantError || len(reply.Result.Content) != 1 {
			t.Fatal(out, diag, err)
		}
		return reply.Result.Content[0].Text
	}
	for _, renamed := range []bool{false, true} {
		if renamed {
			if _, err := store.Rename(peer.Session, "new-routing-address"); err != nil {
				t.Fatal(err)
			}
			peer, _ = store.Read(peer.Session)
		}
		mcpList := tool("list_agents", map[string]any{}, false)
		rc, cliList, diag := invoke(t, "", "list")
		if rc != 0 || diag != "" {
			t.Fatal(rc, diag)
		}
		for _, s := range []store.Session{me, peer} {
			label := core.NoticeLabel(core.LocalParty(s))
			for _, listing := range []string{mcpList, cliList} {
				found := false
				for _, line := range strings.Split(listing, "\n") {
					if strings.Contains(line, s.Address()) && strings.Contains(line, label) {
						found = true
					}
				}
				if !found {
					t.Fatal(s.Address(), label, listing)
				}
			}
		}
	}
	const topic = "Verify short notice"
	for _, recipient := range []store.Session{peer, me} {
		rejected := recipient.Session == me.Session
		got := tool("send_message", map[string]any{"to": recipient.Address(), "message": "private body", "summary": topic}, rejected)
		label := core.NoticeLabel(core.LocalParty(recipient))
		want := "Recipient address: " + recipient.Address() + "\nOutgoing summary for " + label + ": " + topic
		if !strings.Contains(got, want) || strings.Contains(got, "private body") || strings.Contains(got, "> **Cross Ping 发送提醒**") {
			t.Fatal(got, want)
		}
		if rejected {
			if !strings.Contains(got, "can't message yourself") || strings.Contains(got, "Message id:") {
				t.Fatal(got)
			}
			rc, _, diag := invoke(t, "", "send", "--from", me.Address(), "--summary", topic, me.Address(), "private body")
			if rc != 1 || !strings.Contains(diag, want) || !strings.Contains(diag, "can't message yourself") {
				t.Fatal(rc, diag)
			}
		} else {
			_, id, _ := strings.Cut(got, "Message id: ")
			receipt, ok, err := store.ReadReceipt(id)
			if err != nil || !ok || receipt.Status != store.Pending || receipt.To.Session != recipient.Session {
				t.Fatal(got, receipt, err)
			}
		}
	}
}
