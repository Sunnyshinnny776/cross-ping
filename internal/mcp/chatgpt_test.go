package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

const chatInit = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"codex/auth-change":{}}}}}`
const chatReady = `{"jsonrpc":"2.0","method":"notifications/codex/authChanged","params":{"generation":0,"ownerGeneration":0}}`

func chatServer(t *testing.T) Server {
	t.Helper()
	pid := os.Getpid()
	born, ok := proc.StartTime(pid)
	if !ok {
		t.Fatal("host unavailable")
	}
	return Server{Version: "test", Backend: localBackend{}, chat: &chatConnection{host: func() (int, int64, bool) { return pid, born, true }}}
}

func chatLine(t *testing.T, s Server, line string) string {
	t.Helper()
	var out bytes.Buffer
	if err := s.Serve(strings.NewReader(line+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func chatMeta(id string) map[string]any { return map[string]any{"threadId": id, "sessionId": id} }

func TestChatGPTLocalText(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	s := chatServer(t)
	if !strings.Contains(chatLine(t, s, chatInit), "codex/auth-change") {
		t.Fatal("no negotiation")
	}
	var catalog struct{ Result struct{ Tools []tool } }
	if err := json.Unmarshal([]byte(chatLine(t, s, `{"jsonrpc":"2.0","method":"tools/list","id":2}`)), &catalog); err != nil || len(catalog.Result.Tools) != 3 {
		t.Fatal("unexpected tools", err)
	}
	a, b := chatMeta("thread-a"), chatMeta("thread-b")
	if !toolCall(t, s, "list_agents", map[string]any{}, a).IsError {
		t.Fatal("no initial owner notification")
	}
	chatLine(t, s, chatReady)
	for _, meta := range []map[string]any{nil, {"threadId": "thread-a"}, {"sessionId": "thread-a"}, {"threadId": "a", "sessionId": "b"}, {"threadId": "a", "sessionId": "a", "antigravity.google/root_conversation_id": "a"}} {
		if !toolCall(t, s, "list_agents", map[string]any{}, meta).IsError {
			t.Fatal("missing or conflicting metadata")
		}
	}
	if rows, _ := store.Online(); len(rows) != 0 {
		t.Fatal("registered before a valid call")
	}
	header := func(s Server, m map[string]any) string {
		t.Helper()
		r := toolCall(t, s, "list_agents", map[string]any{}, m)
		if r.IsError {
			t.Fatal(r)
		}
		return strings.Split(r.Content[0].Text, ". Notice label:")[0]
	}
	first := header(s, a)
	if r := toolCall(t, s, "list_agents", map[string]any{"session_id": "thread-a"}, a); r.IsError || !strings.HasPrefix(r.Content[0].Text, first) {
		t.Fatal("matching ID changed caller")
	}
	if !toolCall(t, s, "check_inbox", map[string]any{}, nil).IsError || !toolCall(t, s, "check_inbox", map[string]any{"session_id": "thread-a"}, b).IsError {
		t.Fatal("one-session fallback")
	}
	second := header(s, b)
	if first == second || first != header(s, a) {
		t.Fatal("crossed threads")
	}
	rows, _ := store.Online()
	if len(rows) != 2 || rows[0].Cwd != "" || rows[0].Provider != "chatgpt" {
		t.Fatal("unexpected registry")
	}
	to := strings.TrimPrefix(second, "This session is ")
	for name, args := range map[string]map[string]any{
		"send_message":      {"to": "server/remote [123456]", "message": "test", "summary": "x"},
		"set_name":          {"name": "other"},
		"reserve_files":     {"paths": []string{"a"}},
		"list_reservations": {},
		"release_files":     {},
		"save_attachments":  {"message_id": "m1"},
		"share_files":       {"paths": []string{"/tmp/x"}},
	} {
		if !toolCall(t, s, name, args, a).IsError {
			t.Fatal("unexpected capability", name)
		}
	}
	args := map[string]any{"to": to, "message": "local hello", "summary": "test"}
	args["attachments"] = []string{"a"}
	if !toolCall(t, s, "send_message", args, a).IsError {
		t.Fatal("file accepted")
	}
	delete(args, "attachments")
	if r := toolCall(t, s, "send_message", args, a); r.IsError {
		t.Fatal(r)
	}
	if r := toolCall(t, s, "check_inbox", map[string]any{}, a); !strings.Contains(r.Content[0].Text, "No new") {
		t.Fatal("wrong recipient")
	}
	next := chatServer(t)
	chatLine(t, next, chatInit)
	chatLine(t, next, chatReady)
	listing := toolCall(t, next, "list_agents", map[string]any{}, b).Content[0].Text
	if !strings.Contains(listing, "Pending mail.") || strings.Contains(listing, "local hello") {
		t.Fatal("directory should report availability without the body")
	}
	if header(next, b) != second {
		t.Fatal("different address on reconnect")
	}
	if r := toolCall(t, next, "check_inbox", map[string]any{}, b); r.IsError || !strings.Contains(r.Content[0].Text, "local hello") {
		t.Fatal(r)
	}
	if r := toolCall(t, s, "check_inbox", map[string]any{}, b); !strings.Contains(r.Content[0].Text, "No new") {
		t.Fatal("redelivered")
	}
	if r := toolCall(t, s, "send_message", args, a); r.IsError {
		t.Fatal(r)
	}
	chatLine(t, s, strings.Replace(chatReady, "generation\":0", "generation\":1", 1))
	if header(s, b) != second {
		t.Fatal("credential refresh changed address")
	}
	changed := strings.Replace(chatReady, "ownerGeneration\":0", "ownerGeneration\":1", 1)
	chatLine(t, s, changed)
	if !toolCall(t, next, "check_inbox", map[string]any{}, b).IsError {
		t.Fatal("sibling grant not revoked")
	}
	if rows, _ := store.Online(); len(rows) != 0 {
		t.Fatal("stale directory")
	}
	counts := map[string]int{}
	for _, r := range store.ListReceipts() {
		counts[r.Status]++
	}
	if counts[store.Delivered] != 1 || counts[store.Undeliverable] != 1 || len(counts) != 2 {
		t.Fatal("unexpected receipts after revocation", counts)
	}
	fresh := chatServer(t)
	chatLine(t, fresh, chatInit)
	chatLine(t, fresh, changed)
	renewed := header(fresh, b)
	chatLine(t, next, changed)
	if renewed == second || header(fresh, b) != renewed {
		t.Fatal("delayed owner change")
	}
}

func TestChatGPTMissingAuthority(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	s := chatServer(t)
	s.chat.host = func() (int, int64, bool) { return 0, 0, false }
	chatLine(t, s, chatInit)
	chatLine(t, s, chatReady)
	if !toolCall(t, s, "list_agents", map[string]any{}, chatMeta("thread-a")).IsError {
		t.Fatal("untrusted host registered")
	}
}

func TestChatGPTChangedOwnerAcrossConnections(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	s := chatServer(t)
	chatLine(t, s, chatInit)
	chatLine(t, s, chatReady)
	if toolCall(t, s, "list_agents", map[string]any{}, chatMeta("original")).IsError {
		t.Fatal("initial registration failed")
	}
	next := chatServer(t)
	chatLine(t, next, chatInit)
	chatLine(t, next, strings.Replace(chatReady, "ownerGeneration\":0", "ownerGeneration\":1", 1))
	if !toolCall(t, next, "check_inbox", map[string]any{}, chatMeta("original")).IsError {
		t.Fatal("changed revision restored a mailbox")
	}
	if rows, _ := store.Online(); len(rows) != 0 {
		t.Fatal("registration survived owner mismatch")
	}
}
