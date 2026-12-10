//go:build darwin && crossping_test

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestRemoteDirectoryListings(t *testing.T) {
	e := testenv.New(t)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	pid := testenv.StartHost(t, e, "codex").Process.Pid
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(pid))
	for _, id := range []string{"caller", "local-peer"} {
		if _, err := store.Upsert(store.Registration{ID: id, Provider: "codex", HostPID: pid, PreferredName: id, Cwd: e.Home, Status: store.StatusIdle}); err != nil {
			t.Fatal(err)
		}
	}
	peer, _ := store.Read("local-peer")
	callerID := "caller"
	mcpCall := func(method, name string, args map[string]any, failed bool) string {
		t.Helper()
		params := map[string]any{}
		if method == "tools/call" {
			if callerID != "" {
				args["session_id"] = callerID
			}
			params = map[string]any{"name": name, "arguments": args}
		}
		wire, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		rc, out, diag := invoke(t, string(wire), "mcp")
		if rc != 0 || diag != "" {
			t.Fatal(rc, out, diag)
		}
		var r struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
				Tools   []struct{ Name string }
			}
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil || r.Result.IsError != failed {
			t.Fatal(out, err)
		}
		if method == "tools/list" {
			if len(r.Result.Tools) != 9 || !strings.Contains(out, "share_files") {
				t.Fatal(out)
			}
			return out
		}
		if len(r.Result.Content) != 1 {
			t.Fatal(out)
		}
		return r.Result.Content[0].Text
	}
	dir := filepath.Join(e.CrossPingHome, "var", "slack")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(file string, v any) {
		t.Helper()
		if err := store.WriteJSON(filepath.Join(dir, file), v); err != nil {
			t.Fatal(err)
		}
	}
	state, err := filepath.EvalSymlinks(e.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	const instance = "00000000-0000-4000-8000-000000000001"
	const conn = "00000000-0000-4000-8000-000000000002"
	status := slack.AdapterStatus{Instance: instance, Connection: conn, StateDir: state, PID: os.Getpid(), Phase: "connected", OwnsState: true}
	now := time.Now().UnixMilli()
	fresh := slack.DirectoryEntry{Party: core.Party{Remote: true, Host: "laptop", Name: "codex.work.cyclone", Provider: "codex", Ref: "67b3d6", PeerKey: "T1/B1/C1/B2/U2", RemoteID: "2b974ba4b46a6ad212257bfb18704c6fd0e5a544"}, Status: "busy", ExpiresAt: now + 90000}
	expired := slack.DirectoryEntry{Party: core.Party{Remote: true, Host: "laptop", Name: "old-peer", Provider: "agy", Ref: "cd5b94", PeerKey: "T1/B1/C1/B2/U2", RemoteID: "a4e976a3d3fc6d0b40453de216fbbe2e9aaecdc4"}, Status: "idle", ExpiresAt: now - 1}
	bot := slack.DirectoryEntry{Party: core.Party{Remote: true, Name: "buildbot", Ref: "a9cef7", PeerKey: "T1/B1/C2/B3/U3", AcceptsAttachments: true}}
	snapshot := func(entries []slack.DirectoryEntry) {
		write("directory.json", map[string]any{"instance": instance, "connection": conn, "generatedAt": now, "recipients": entries})
	}
	const address = "laptop/codex.work.cyclone [67b3d6]"
	check := func(stage string, visible, broken bool) {
		t.Helper()
		rc, out, diag := invoke(t, "", "list")
		if (rc != 0) != broken || (diag != "") != broken {
			t.Fatal(stage, rc, out, diag)
		}
		mcp := mcpCall("tools/call", "list_agents", map[string]any{}, broken)
		for _, s := range []string{out, mcp} {
			if !strings.Contains(s, peer.Address()) || strings.Contains(s, "old-peer") || strings.Contains(s, "@laptop") || strings.Contains(s, "laptop/laptop/") {
				t.Fatal(stage, s)
			}
			if strings.Contains(s, address+" · codex · busy · Remote · Notice label: codex · cyclone") != visible || strings.Contains(s, "buildbot [a9cef7] · Remote · Notice label: buildbot") != visible {
				t.Fatal(stage, s)
			}
		}
	}
	write("status.json", status)
	entries := []slack.DirectoryEntry{fresh, expired, bot}
	snapshot(entries)
	check("stopped with old snapshot", false, false)
	lock, ok, err := store.TryFileLock(filepath.Join(dir, "adapter.lock"))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer lock.Release()
	check("connected", true, false)
	mcpCall("tools/list", "", nil, false)
	const topic = "Migration review"
	const body = "Review the migration.\nDetails stay in the envelope."
	rc, out, d := invoke(t, "", "send", "--from", "caller", "--summary", topic, address, body)
	if rc != 0 || d != "" {
		t.Fatal(rc, out, d)
	}
	sent := []string{out, mcpCall("tools/call", "send_message", map[string]any{"to": address, "message": body, "summary": topic}, false)}
	for _, result := range sent {
		_, id, ok := strings.Cut(result, "Message id: ")
		id = strings.TrimSpace(id)
		if !ok || !store.ValidMessageID(id) || !strings.Contains(result, "Recipient address: "+address) || !strings.Contains(result, "Outgoing summary for codex · cyclone: "+topic) || !strings.Contains(result, "Queued for the Slack adapter.") || strings.Contains(result, body) {
			t.Fatal(result)
		}
		r, ok, err := store.ReadReceipt(id)
		if err != nil || !ok || r.Status != store.Pending || r.From.Session != "caller" || r.From.Remote || r.To != fresh.Party || r.Summary != topic {
			t.Fatal(r, err)
		}
		var m core.Message
		if !store.ReadJSON(filepath.Join(e.StateDir, "outbox", id+".json"), &m) || m.ID != id || m.Body != body || m.Summary != topic || m.From != r.From || m.To != r.To {
			t.Fatal(m)
		}
	}
	thread := address + "#1234567890.123456"
	for _, args := range [][]string{
		{"send", "--from", "caller", thread, "reply"},
		{"send", "--from", address, "local-peer", "invalid sender"},
		{"send", "--from", "caller", "--attach", "file", address, "upload"},
		{"send", "--from", "caller", "laptop/codex.work.cyclone [000000]", "wrong ref"},
		{"send", "--from", "caller", "67b3d6", "unqualified remote ref"},
	} {
		if rc, out, d := invoke(t, "", args...); rc == 0 || out != "" || d == "" {
			t.Fatal(args, rc, out, d)
		}
	}
	for _, args := range []map[string]any{
		{"to": thread, "message": "reply", "summary": topic},
		{"to": address, "attachments": []string{"file"}, "message": "file", "summary": topic},
		{"to": address, "notify_when_idle": true, "message": "subscribe", "summary": topic},
	} {
		mcpCall("tools/call", "send_message", args, true)
	}
	mcpCall("tools/call", "share_files", map[string]any{"to": address, "paths": []string{"/file"}}, true)
	status.Phase = "reconnecting"
	write("status.json", status)
	check("reconnecting", false, false)
	status.Phase = "connected"
	write("status.json", status)
	snapshot([]slack.DirectoryEntry{expired})
	check("expired", false, false)
	if rc, _, _ := invoke(t, "", "send", "--from", "caller", address, "stale"); rc != 1 {
		t.Fatal(rc)
	}
	mcpCall("tools/call", "send_message", map[string]any{"to": address, "message": "stale", "summary": topic}, true)
	if files, err := os.ReadDir(filepath.Join(e.StateDir, "outbox")); err != nil || len(files) != 2 || len(store.ListReceipts()) != 2 {
		t.Fatal(files, store.ListReceipts(), err)
	}

	snapshot([]slack.DirectoryEntry{})
	check("empty", false, false)
	write("directory.json", map[string]any{"instance": instance, "connection": conn})
	check("invalid snapshot preserves locals", false, true)

	// Local routing is independent of a broken Slack snapshot.
	if rc, _, d := invoke(t, "", "send", "--from", "caller", "local-peer", "local message"); rc != 0 {
		t.Fatal(rc, d)
	}
	mcpCall("tools/call", "send_message", map[string]any{"to": "local-peer", "message": "local message", "summary": topic}, false)

	// An accepted inbound message is durable evidence for the original
	// recipient even before the worker has written the separate binding.
	owner, _ := store.Read(callerID)
	for _, bound := range []struct {
		party    core.Party
		sourceID string
	}{{fresh.Party, "moriginal"}, {bot.Party, "Ev123"}} {
		remote := bound.party
		remote.Thread = "1234567890.123456"
		replyAddress := core.Address(remote)
		inboundID, err := slack.InboundID(remote.PeerKey, bound.sourceID)
		if err != nil {
			t.Fatal(err)
		}
		proof := store.Receipt{ID: inboundID, From: remote, To: core.LocalParty(owner), Status: store.Delivered, CreatedAt: now, UpdatedAt: now}
		if err := store.CreateReceipt(proof); err != nil {
			t.Fatal(err)
		}
		rc, out, d := invoke(t, "", "send", "--from", owner.Address(), "--summary", topic, replyAddress, body)
		if rc != 0 || d != "" {
			t.Fatal(rc, out, d)
		}
		mcpReply := mcpCall("tools/call", "send_message", map[string]any{"to": replyAddress, "message": body, "summary": topic}, false)
		for _, result := range []string{out, mcpReply} {
			_, id, _ := strings.Cut(result, "Message id: ")
			var queued core.Message
			if !strings.Contains(result, "Recipient address: "+replyAddress+"\n") || !store.ReadJSON(filepath.Join(e.StateDir, "outbox", strings.TrimSpace(id)+".json"), &queued) || queued.From.Session != callerID || queued.To != remote || queued.Summary != topic || queued.Body != body {
				t.Fatal(result, queued)
			}
		}
	}
	// The same base is a live top-level address, but another local sender
	// must not get a new top-level message when the thread check fails.
	snapshot(entries)
	count := len(store.ListReceipts())
	callerID = "local-peer"
	if rc, _, d := invoke(t, "", "send", "--from", callerID, thread, "foreign reply"); rc != 1 || !strings.Contains(d, "does not belong") {
		t.Fatal(rc, d)
	}
	failure := mcpCall("tools/call", "send_message", map[string]any{"to": thread, "message": "foreign reply", "summary": topic}, true)
	if !strings.Contains(failure, "does not belong") || len(store.ListReceipts()) != count {
		t.Fatal(failure)
	}
	if _, err := os.Stat(filepath.Join(e.StateDir, "slack-threads")); !os.IsNotExist(err) {
		t.Fatalf("entry point wrote thread bindings: %v", err)
	}

	// A fresh remote directory is still useful to an unregistered operator.
	for _, id := range []string{"caller", "local-peer"} {
		if err := store.RemoveSession(id); err != nil {
			t.Fatal(err)
		}
	}
	callerID = ""
	snapshot(entries)
	rc, out, diag := invoke(t, "", "list")
	if rc != 0 || diag != "" || !strings.Contains(out, address) || strings.Contains(out, "No sessions online.") {
		t.Fatal(rc, out, diag)
	}
	if result := mcpCall("tools/call", "list_agents", map[string]any{}, false); !strings.Contains(result, address) || strings.Contains(result, "No other sessions online.") {
		t.Fatal(result)
	}
}
