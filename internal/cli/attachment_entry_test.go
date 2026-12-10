//go:build crossping_test && darwin

package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestAttachmentEntrySources(t *testing.T) {
	testAttachmentEntrySources(t, "codex")
}

func TestAgyFileSendNotices(t *testing.T) {
	testAttachmentEntrySources(t, "agy")
}

func testAttachmentEntrySources(t *testing.T, provider string) {
	t.Helper()
	e := testenv.New(t)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	pid := testenv.StartHost(t, e, provider).Process.Pid
	t.Setenv("CROSS_PING_AGENT", provider+":"+strconv.Itoa(pid))
	const key = "T1/B1/C1/B2/U2"
	remote := core.Party{Remote: true, PeerKey: key, RemoteID: "2b974ba4b46a6ad212257bfb18704c6fd0e5a544", Host: "laptop", Name: "codex.work.cyclone", NoticeName: "cyclone", Ref: "67b3d6", Provider: "codex", AcceptsAttachments: true}
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	addOwner := func(id, parent string) (store.Session, string, string) {
		t.Helper()
		s, err := store.Upsert(store.Registration{ID: id, HostPID: pid, Provider: provider, Status: store.StatusIdle, Cwd: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		from := remote
		from.Thread = parent
		in, err := slack.InboundID(key, "m"+id)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(e.CrossPingHome, "var", "attachments", time.Now().Format(time.DateOnly), in, "F1", "download.txt")
		write(path, "received by "+id)
		r := store.Receipt{ID: in, From: from, To: core.LocalParty(s), CreatedAt: time.Now().UnixMilli(), Status: store.Delivered, Attachments: []string{path}}
		if err := store.CreateReceipt(r); err != nil {
			t.Fatal(err)
		}
		return s, core.Address(from), path
	}
	owner, thread, download := addOwner("owner", "1234567890.123456")
	other, otherThread, _ := addOwner("other", "1234567890.123457")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	write(outside, "external")
	write(filepath.Join(owner.Cwd, "notes.txt"), "notes")
	const summary = "File review"
	mcp := func(name, id, address, key, path string, wantError bool) string {
		t.Helper()
		args := map[string]any{"to": address, "summary": summary, "session_id": id, key: []string{path}}
		params := map[string]any{"name": name, "arguments": args}
		cmd := []string{"mcp"}
		if provider == "agy" {
			cmd = append(cmd, "--provider", "agy")
			params["_meta"] = map[string]any{"antigravity.google/root_conversation_id": id}
		}
		wire, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
		rc, out, d := invoke(t, string(wire), cmd...)
		var reply struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || rc != 0 || d != "" || reply.Result.IsError != wantError || len(reply.Result.Content) != 1 {
			t.Fatal(name, out, d, err)
		}
		text := reply.Result.Content[0].Text
		if provider == "agy" && !wantError {
			public, details, ok := strings.Cut(text, "\n\nTool details")
			want := "> **Cross Ping 发送提醒** · codex · cyclone: " + summary + " · 已在本地排队，等待远端确认"
			_, mid, _ := strings.Cut(details, "Message id: ")
			r, found, err := store.ReadReceipt(mid)
			if !ok || !strings.Contains(public, "copy only the following notice line verbatim") || !strings.HasSuffix(public, "\n"+want) || strings.Count(public, "> **Cross Ping 发送提醒**") != 1 ||
				strings.Contains(public, address) || strings.Contains(public, remote.Ref) || strings.Contains(public, mid) ||
				!strings.Contains(details, "Recipient address: "+address) || err != nil || !found || !r.To.Remote || r.Status != store.Pending || r.PostedAt != 0 {
				t.Errorf("%s notice / pending receipt: %q, %+v, %v", name, text, r, err)
			}
		}
		return text
	}
	verify := func(result, contents string) {
		t.Helper()
		_, id, ok := strings.Cut(result, "Message id: ")
		var m core.Message
		if !ok || !store.ReadJSON(filepath.Join(e.StateDir, "outbox", strings.TrimSpace(id)+".json"), &m) || m.From.Session != owner.Session || core.Address(m.To) != thread || m.Summary != summary || len(m.Attachments) != 1 {
			t.Fatal(result, m)
		}
		data, err := os.ReadFile(m.Attachments[0])
		if err != nil || string(data) != contents {
			t.Fatal(string(data), err)
		}
	}
	rc, out, d := invoke(t, "", "send", "--from", owner.Session, "--attach", "notes.txt", "--summary", summary, thread)
	if rc != 0 || d != "" {
		t.Fatal(rc, out, d)
	}
	verify(out, "notes")
	verify(mcp("send_message", owner.Session, thread, "attachments", download, false), "received by owner")
	verify(mcp("share_files", owner.Session, thread, "paths", outside, false), "external")
	for _, tc := range []struct{ tool, id, to, key, path, why string }{
		{"send_message", owner.Session, thread, "attachments", outside, "Use share_files"},
		{"send_message", other.Session, otherThread, "attachments", download, "original recipient"},
		{"share_files", owner.Session, thread, "paths", "notes.txt", "absolute"},
		{"share_files", owner.Session, thread, "paths", download, "cannot be shared"},
		{"share_files", owner.Session, other.Address(), "paths", outside, "remote"},
		{"share_files", "not-registered", thread, "paths", outside, "Invalid session_id"},
	} {
		if got := mcp(tc.tool, tc.id, tc.to, tc.key, tc.path, true); !strings.Contains(got, tc.why) {
			t.Fatal(got)
		}
	}
	if files, err := os.ReadDir(filepath.Join(e.StateDir, "outbox")); err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
}

func TestMCPReceivedWorkspaceSave(t *testing.T) {
	e := testenv.New(t)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	pid := testenv.StartHost(t, e, "codex").Process.Pid
	t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(pid))
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	register := func(id string) store.Session {
		t.Helper()
		s, err := store.Upsert(store.Registration{ID: id, Provider: "codex", HostPID: pid, Cwd: work})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	recipient := register("recipient")
	other := register("other")
	mid := "s" + strings.Repeat("1", 40)
	const contents = "batch,count\nA,2\n"
	saved, err := attach.SaveDownloads("2026-12-04", mid, []attach.Download{{ID: "F1", Name: "counts.csv", Size: int64(len(contents))}}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(contents)), nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.Send(core.SendRequest{From: core.Party{Remote: true, Host: "mac", Provider: "claude", Name: "sender", Ref: "123456", RemoteID: strings.Repeat("a", 40), PeerKey: "T/B/C/RB/U"}, To: core.LocalParty(recipient), ReceivedID: mid, Attachments: saved, Body: "Read the attached CSV."}); err != nil {
		t.Fatal(err)
	}
	call := func(tool, sessionID string, wantError bool) string {
		t.Helper()
		args := map[string]any{"session_id": sessionID}
		if tool == "save_attachments" {
			args["message_id"] = mid
		}
		wire, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		rc, out, debug := invoke(t, string(wire), "mcp")
		var reply struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || rc != 0 || debug != "" || reply.Result.IsError != wantError || len(reply.Result.Content) != 1 {
			t.Fatal(tool, out, debug, err)
		}
		return reply.Result.Content[0].Text
	}
	call("save_attachments", recipient.Session, true)
	envelope := call("check_inbox", recipient.Session, false)
	if !strings.Contains(envelope, `save_attachments(message_id="`+mid+`", session_id="recipient")`) {
		t.Fatal(envelope)
	}
	call("save_attachments", other.Session, true)
	if _, err = os.Stat(filepath.Join(work, ".crossping-inbox")); !os.IsNotExist(err) {
		t.Fatal("workspace populated without a save by the original recipient")
	}
	reply := call("save_attachments", recipient.Session, false)
	dst := filepath.Join(work, ".crossping-inbox", mid, "F1", "counts.csv")
	if reply != "Workspace copies:\n"+dst {
		t.Fatal(reply)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != contents {
		t.Fatal("workspace copy", string(got), err)
	}
	if err = os.WriteFile(dst, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(saved[0]); err != nil || string(got) != contents {
		t.Fatal("private original", string(got), err)
	}
}
