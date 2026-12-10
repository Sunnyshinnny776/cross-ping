//go:build darwin && crossping_test

package cli

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Feishu recipients show when their device was last heard instead of a status, and a send to a
// device quiet for more than 15 minutes says so without holding the message back.
func TestFeishuLastHeard(t *testing.T) {
	e := testenv.New(t)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	pid := testenv.StartHost(t, e, "codex").Process.Pid
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(pid))
	if _, err := store.Upsert(store.Registration{ID: "caller", Provider: "codex", HostPID: pid, PreferredName: "caller", Cwd: e.Home, Status: store.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.CrossPingHome, "var", "feishu")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := filepath.EvalSymlinks(e.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	entry := func(host, open string, heard time.Duration) feishu.DirectoryEntry {
		key, err := feishu.PeerKey("tenant1", "cli_a1", "oc_c1", open)
		if err != nil {
			t.Fatal(err)
		}
		id := strings.Repeat("ab", 20)
		sum := sha1.Sum([]byte(key + "/" + id))
		return feishu.DirectoryEntry{Party: core.Party{Remote: true, Channel: store.ChannelFeishu, PeerKey: key, Host: host, Name: "claude.proj.copper",
			Provider: "claude", RemoteID: id, Ref: hex.EncodeToString(sum[:])[:6]}, LastHeard: time.Now().Add(-heard).UnixMilli()}
	}
	quiet, recent := entry("xp-b", "ou_b", 3*time.Hour+time.Minute), entry("xp-c", "ou_c", 0)
	const instance, conn = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	for file, v := range map[string]any{
		"status.json":    feishu.AdapterStatus{Instance: instance, Connection: conn, StateDir: state, PID: os.Getpid(), Phase: "connected", OwnsState: true},
		"directory.json": map[string]any{"instance": instance, "connection": conn, "generatedAt": time.Now().UnixMilli(), "recipients": []feishu.DirectoryEntry{quiet, recent}},
	} {
		if err := store.WriteJSON(filepath.Join(dir, file), v); err != nil {
			t.Fatal(err)
		}
	}
	lock, ok, err := store.TryFileLock(filepath.Join(dir, "adapter.lock"))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer lock.Release()
	mcp := func(tool string, args map[string]any) string {
		t.Helper()
		args["session_id"] = "caller"
		wire, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		rc, out, diag := invoke(t, string(wire), "mcp")
		var r struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(out), &r); rc != 0 || diag != "" || err != nil || r.Result.IsError || len(r.Result.Content) != 1 {
			t.Fatal(rc, out, diag, err)
		}
		return r.Result.Content[0].Text
	}
	rc, list, diag := invoke(t, "", "list")
	if rc != 0 || diag != "" {
		t.Fatal(rc, list, diag)
	}
	for _, out := range []string{list, mcp("list_agents", map[string]any{})} {
		for entry, heard := range map[feishu.DirectoryEntry]string{quiet: "last heard 3h ago", recent: "last heard just now"} {
			if want := core.Address(entry.Party) + " · claude · " + heard + " · Remote"; !strings.Contains(out, want) {
				t.Fatalf("missing %q in %s", want, out)
			}
		}
	}
	for _, tc := range []struct {
		to   feishu.DirectoryEntry
		note string
	}{{quiet, " xp-b was last heard 3h ago.\nMessage id: "}, {recent, ""}} {
		address := core.Address(tc.to.Party)
		rc, out, diag := invoke(t, "", "send", "--from", "caller", "--summary", "Build status", address, "body")
		if rc != 0 || diag != "" {
			t.Fatal(rc, out, diag)
		}
		for _, result := range []string{out, mcp("send_message", map[string]any{"to": address, "message": "body", "summary": "Build status"})} {
			if tc.note == "" && strings.Contains(result, "last heard") || !strings.Contains(result, tc.note) {
				t.Fatalf("note %q: %s", tc.note, result)
			}
			_, id, _ := strings.Cut(result, "Message id: ")
			if r, ok, err := store.ReadReceipt(strings.TrimSpace(id)); err != nil || !ok || r.Status != store.Pending || r.To != tc.to.Party {
				t.Fatal("the message was not queued:", r, err)
			}
		}
	}
}
