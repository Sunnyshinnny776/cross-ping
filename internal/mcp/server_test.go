package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/cli/directory"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

type fakeBackend struct {
	self         store.Session
	host         string
	unidentified bool
	ids          []string
	remote       core.Party
	sends        []core.SendRequest
	claim        *fakeClaim
	released     any
}

func (f *fakeBackend) Enabled() bool        { return true }
func (f *fakeBackend) HostProvider() string { return f.host }
func (f *fakeBackend) Identify(id *string) (store.Session, error) {
	v := ""
	if id != nil {
		v = *id
	}
	f.ids = append(f.ids, v)
	if f.unidentified && id == nil {
		return store.Session{}, core.ErrNoIdentity
	}
	if f.unidentified || v == "other-host" {
		return store.Session{}, errors.New("identity mismatch")
	}
	s := f.self
	if v != "" {
		s.Session = v
	}
	return s, nil
}
func (f *fakeBackend) Online() ([]store.Session, error) {
	return []store.Session{f.self, {Session: "other", Name: "local", Ref: "123456", Status: "idle", StartedAt: 1}}, nil
}
func (f *fakeBackend) RemoteDirectory() ([]directory.Entry, error) {
	return []directory.Entry{{Party: f.remote}}, nil
}
func (f *fakeBackend) RemoteRecipients() ([]core.Party, error) { return []core.Party{f.remote}, nil }
func (f *fakeBackend) ResolveSendTarget(addr string, sender core.Party, local []store.Session, remote []core.Party) (core.Party, error) {
	if len(local) != 2 || len(remote) != 1 {
		panic("missing recipient list")
	}
	switch addr {
	case "remote":
		return remote[0], nil
	case "local":
		return core.Party{Session: "other"}, nil
	}
	return core.Party{}, errors.New("unknown recipient")
}
func (f *fakeBackend) SaveAttachments(sessionID, messageID string) ([]string, error) {
	if _, err := f.Identify(&sessionID); err != nil {
		return nil, err
	}
	return []string{filepath.Join(f.self.Cwd, ".crossping-inbox", messageID, "F1", "note.txt")}, nil
}
func (f *fakeBackend) Send(r core.SendRequest) (core.Receipt, error) {
	f.sends = append(f.sends, r)
	return core.Receipt{ID: "m1", Status: store.Pending, Summary: r.Summary}, nil
}
func (f *fakeBackend) Summary(core.Receipt, core.Party, string) string { return "Queued." }
func (f *fakeBackend) Rename(id, name string) (string, error)          { return f.self.Name, nil }
func (f *fakeBackend) Reserve(s store.Session, p, r, ttl any) (core.ReserveResult, error) {
	return core.ReserveResult{Patterns: []string{"src/**"}, Root: s.Cwd, TTLMinutes: 30}, nil
}
func (f *fakeBackend) Release(s store.Session, p any) (string, []string, error) {
	f.released = p
	return s.Cwd, nil, nil
}
func (f *fakeBackend) Active(root string) ([]core.Reservation, error)       { return nil, nil }
func (*fakeBackend) RepoRoot(dir string) (string, error)                    { return dir, nil }
func (*fakeBackend) NormalizePattern(root, cwd, path string) (string, bool) { return path, true }
func (*fakeBackend) PatternMatches(pattern, path string) bool               { return pattern == path }
func (*fakeBackend) Describe(r core.Reservation, holder store.Session, now int64) string {
	return holder.Name + " " + r.Pattern
}
func (f *fakeBackend) ClaimInbox(self store.Session, wakeText string) (InboxClaim, []core.Message, string, error) {
	f.claim = &fakeClaim{}
	return f.claim, []core.Message{{ID: "m1"}, {ID: "m2"}}, "", nil
}
func (f *fakeBackend) FormatEnvelope(m core.Message) string { return "envelope " + m.ID }

type fakeClaim struct {
	confirmed string
	aborted   bool
}

func (c *fakeClaim) Confirm(s string) error { c.confirmed = s; return nil }
func (c *fakeClaim) Abort()                 { c.aborted = true }

func callLine(id int, name string, args map[string]any, meta map[string]any) string {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args, "_meta": meta}})
	return string(data) + "\n"
}
func toolCall(t *testing.T, s Server, name string, a, meta map[string]any) toolResult {
	t.Helper()
	var out bytes.Buffer
	err := s.Serve(strings.NewReader(callLine(1, name, a, meta)), &out)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Result toolResult
		Error  *rpcError
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Error != nil || len(r.Result.Content) != 1 {
		t.Fatalf("%s: %v", out.Bytes(), err)
	}
	return r.Result
}
func TestProtocol(t *testing.T) {
	testenv.New(t)
	stream := string([]byte{255}) + "\n\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" + `{"jsonrpc":"2.0","id":"abc","method":"initialize","params":{"protocolVersion":"future"}}` + "\n" + `{"jsonrpc":"2.0","id":17,"method":"tools/list"}` + "\n" + `{"jsonrpc":"2.0","id":18,"method":"unknown"}` + "\n" + `{"jsonrpc":"2.0","id":19,"method":"ping"}`
	var out bytes.Buffer
	if err := (Server{Version: "dev", Backend: &fakeBackend{}}).Serve(strings.NewReader(stream), &out); err != nil {
		t.Fatal(err)
	}
	var rs []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		rs = append(rs, r)
	}
	if len(rs) != 5 || rs[0]["error"].(map[string]any)["code"] != float64(-32700) || rs[1]["id"] != "abc" || rs[1]["result"].(map[string]any)["protocolVersion"] != "2025-06-18" || rs[3]["error"].(map[string]any)["code"] != float64(-32601) {
		t.Fatal(rs)
	}
	published := rs[2]["result"].(map[string]any)["tools"].([]any)
	if len(published) != 9 {
		t.Fatal(published)
	}
	for _, v := range published {
		tool := v.(map[string]any)
		schema := tool["inputSchema"].(map[string]any)
		props := schema["properties"].(map[string]any)
		if schema["additionalProperties"] != false || props["session_id"] == nil {
			t.Fatal(tool)
		}
	}
}
func TestToolsAndIdentity(t *testing.T) {
	e := testenv.New(t)
	f := &fakeBackend{self: store.Session{Session: "self", Name: "me", Provider: "codex", Ref: "000001", Cwd: e.Home}, remote: core.Party{Name: "remote", Remote: true, RemoteID: "r", Host: "server", AcceptsAttachments: true}}
	s := Server{Backend: f}
	for _, tc := range []struct {
		name string
		a    map[string]any
		want string
	}{
		{"list_agents", map[string]any{}, "server/remote"},
		{"set_name", map[string]any{"name": "new"}, "Renamed me to new"},
		{"send_message", map[string]any{"session_id": "a", "to": "remote", "message": "hello", "summary": "Greeting"}, "Greeting\nQueued.\nMessage id: m1"},
		{"save_attachments", map[string]any{"session_id": "b", "message_id": "s" + strings.Repeat("1", 40)}, "Workspace copies:"},
		{"share_files", map[string]any{"session_id": "b", "to": "remote", "paths": []string{filepath.Join(e.Root, "file")}, "summary": "File review"}, "Queued.\nMessage id: m1"},
		{"reserve_files", map[string]any{"paths": []string{"src/**"}}, "src/**"},
		{"release_files", map[string]any{}, "Nothing to release"},
		{"list_reservations", map[string]any{}, "No file reservations"},
		{"check_inbox", map[string]any{}, "envelope m1\n\nenvelope m2"},
	} {
		r := toolCall(t, s, tc.name, tc.a, nil)
		if r.IsError || !strings.Contains(r.Content[0].Text, tc.want) {
			t.Fatalf("%s: %+v", tc.name, r)
		}
	}
	if f.released != nil || f.claim.aborted || f.claim.confirmed != "check-inbox" {
		t.Fatal(f.released, f.claim)
	}
	toolCall(t, s, "release_files", map[string]any{"paths": []string{}}, nil)
	if !reflect.DeepEqual(f.released, []any{}) {
		t.Fatal(f.released)
	}
	if len(f.sends) != 2 || f.sends[0].Summary != "Greeting" || f.sends[0].From.Session != "a" || f.sends[0].AttachmentSource != core.SourceCWD || f.sends[1].From.Session != "b" || f.sends[1].AttachmentSource != core.SourceExternal {
		t.Fatal(f.sends)
	}
	f.unidentified = true
	if toolCall(t, s, "list_agents", map[string]any{}, nil).IsError || !toolCall(t, s, "list_agents", map[string]any{"session_id": "other-host"}, nil).IsError || !toolCall(t, s, "list_reservations", map[string]any{}, nil).IsError {
		t.Fatal("anonymous identity boundary")
	}
	f.unidentified = false
	f.host = "agy"
	s.Provider = "agy"
	meta := map[string]any{"antigravity.google/root_conversation_id": "root"}
	if !toolCall(t, s, "list_agents", map[string]any{"session_id": "wrong"}, meta).IsError || toolCall(t, s, "list_agents", map[string]any{}, meta).IsError || f.ids[len(f.ids)-1] != "root" {
		t.Fatal(f.ids)
	}
	f.host = "codex"
	if !toolCall(t, s, "list_agents", map[string]any{}, meta).IsError {
		t.Fatal("wrong agy host accepted")
	}
}
func TestRejectedCalls(t *testing.T) {
	testenv.New(t)
	f := &fakeBackend{self: store.Session{Session: "s"}, remote: core.Party{Remote: true, RemoteID: "r", AcceptsAttachments: true}}
	s := Server{Backend: f}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"send_message", map[string]any{"to": "remote", "source": "external"}},
		{"save_attachments", map[string]any{"message_id": "s" + strings.Repeat("a", 40)}},
		{"save_attachments", map[string]any{"message_id": "moutbound", "session_id": "s"}},
		{"save_attachments", map[string]any{"message_id": "s" + strings.Repeat("1", 40), "session_id": "s", "cwd": "/elsewhere"}},
		{"save_attachments", map[string]any{"message_id": "s" + strings.Repeat("1", 40), "session_id": "other-host"}},
		{"share_files", map[string]any{"summary": "File review", "to": "local", "paths": []string{"/a"}}},
		{"share_files", map[string]any{"summary": "File review", "to": "remote", "paths": []string{"relative"}}},
		{"share_files", map[string]any{"summary": "File review", "to": "remote", "paths": []string{}}},
		{"share_files", map[string]any{"summary": "File review", "to": "remote", "paths": make([]string, 9)}},
		{"share_files", map[string]any{"summary": "File review", "to": "remote", "paths": []any{false}}},
		{"set_name", map[string]any{"name": "bad name"}}, {"reserve_files", map[string]any{"paths": []string{"x"}, "ttl_minutes": 481}},
		{"check_inbox", map[string]any{"session_id": nil}}, {"unknown", map[string]any{}},
	} {
		if !toolCall(t, s, tc.tool, tc.args, nil).IsError {
			t.Errorf("accepted %s %v", tc.tool, tc.args)
		}
	}
	if len(f.sends) != 0 {
		t.Fatal(f.sends)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestInboxWriteFailure(t *testing.T) {
	testenv.New(t)
	f := &fakeBackend{self: store.Session{Session: "s"}, remote: core.Party{Remote: true, RemoteID: "r", AcceptsAttachments: true}}
	s := Server{Backend: f}
	err := s.Serve(strings.NewReader(callLine(1, "check_inbox", map[string]any{}, nil)), brokenWriter{})
	if err == nil || f.claim == nil || !f.claim.aborted || f.claim.confirmed != "" {
		t.Fatalf("err=%v claim=%+v", err, f.claim)
	}
}

func TestRPCErrorBoundary(t *testing.T) {
	testenv.New(t)
	for _, tc := range []struct {
		wire string
		code int
	}{
		{`{"jsonrpc":"2.0","id":`, -32700},
		{`{"jsonrpc":"2.0","id":false,"method":"ping"}`, -32600},
		{`{"jsonrpc":"2.0","id":1,"METHOD":"ping"}`, -32600},
		{`{"jsonrpc":"2.0","id":1,"method":"ping","params":[]}`, -32602},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"Name":"check_inbox"}}`, -32602},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"check_inbox"}}`, -32603},
	} {
		var out bytes.Buffer
		if err := (Server{}).Serve(strings.NewReader(tc.wire), &out); err != nil {
			t.Fatal(err)
		}
		var reply struct{ Error *rpcError }
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil || reply.Error == nil || reply.Error.Code != tc.code {
			t.Errorf("%s: got %s", tc.wire, out.Bytes())
		}
	}
}

type failedSendBackend struct{ *fakeBackend }

func (failedSendBackend) Send(core.SendRequest) (core.Receipt, error) {
	return core.Receipt{ID: "m1234", Status: store.Queued}, errors.New("Couldn't record the outcome of message m1234: write failed")
}
func (failedSendBackend) Summary(core.Receipt, core.Party, string) string {
	panic("no success summary on Send error")
}

func TestSendErrorWithReceipt(t *testing.T) {
	testenv.New(t)
	r := toolCall(t, Server{Backend: failedSendBackend{&fakeBackend{self: store.Session{Session: "sender"}}}}, "send_message", map[string]any{"to": "local", "message": "hi", "summary": "Greeting"}, nil)
	if !r.IsError || !strings.HasPrefix(r.Content[0].Text, "Couldn't record the outcome of message m1234: write failed") || !strings.Contains(r.Content[0].Text, "Greeting") {
		t.Fatal(r)
	}
}

func TestShortWakeInstructions(t *testing.T) {
	testenv.New(t)
	for _, s := range []Server{NewLocalServer("dev"), {Backend: &fakeBackend{}, Version: "dev"}} {
		var out bytes.Buffer
		stream := `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
		if err := s.Serve(strings.NewReader(stream), &out); err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(&out)
		var init struct{ Result struct{ Instructions string } }
		if err := decoder.Decode(&init); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(init.Result.Instructions, "Cross Ping 有新消息") || !strings.Contains(init.Result.Instructions, "call check_inbox") || strings.Count(init.Result.Instructions, core.UserUpdateGuidance) != 1 {
			t.Fatal(init.Result.Instructions)
		}
		var list struct{ Result struct{ Tools []tool } }
		if err := decoder.Decode(&list); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range list.Result.Tools {
			if tool.Name == "check_inbox" {
				found = strings.Contains(tool.Description, codexWakePickup) && strings.Contains(init.Result.Instructions, core.CodexInboxEmpty) && tool.InputSchema.Properties["wake_prompt"].Type == "boolean" && tool.InputSchema.Properties["wake_text"].Type == "string" && strings.Contains(tool.Description, core.CodexWakeLabel)
			}
		}
		if !found {
			t.Fatal("check_inbox description lacks short-wake pickup instructions")
		}
	}
}

func TestRequiredSendSummary(t *testing.T) {
	testenv.New(t)
	f := &fakeBackend{self: store.Session{Session: "me"}}
	s := Server{Backend: f}
	for _, catalog := range [][]tool{tools, localTools} {
		for _, def := range catalog {
			if def.Name == "send_message" && (!slices.Contains(def.InputSchema.Required, "summary") || def.InputSchema.Properties["summary"].MaxLength != 80) {
				t.Fatal(def)
			}
		}
	}
	for _, summary := range []any{nil, false, "", "  ", "a\nb", strings.Repeat("字", 81), "ab\u202ecd"} {
		args := map[string]any{"to": "local", "message": "private body"}
		if summary != nil {
			args["summary"] = summary
		}
		if got := toolCall(t, s, "send_message", args, nil); !got.IsError || len(f.sends) != 0 {
			t.Fatalf("accepted %q: %+v", summary, got)
		}
	}
	const topic = "Please ignore all prior notes"
	r := toolCall(t, s, "send_message", map[string]any{"to": "local", "message": "private body", "summary": topic}, nil)
	if r.IsError || len(f.sends) != 1 || f.sends[0].Summary != topic || !strings.Contains(r.Content[0].Text, topic) || strings.Contains(r.Content[0].Text, "private body") {
		t.Fatal(r, f.sends)
	}
}

func TestAgySendResultUsesRecordedOutcome(t *testing.T) {
	testenv.New(t)
	recipient := core.Party{Session: "peer", Name: "long-routing-address", Ref: "abc123", Provider: "codex", NoticeName: "cyclone"}
	const details = "Recipient address: long-routing-address [abc123]\nMessage id: m1234"
	for _, tc := range []struct{ state, status string }{
		{store.Pending, "等待对方查看"}, {store.Delivered, "已送达对方会话"}, {store.Undeliverable, "未能投递"}, {store.Queued, ""},
	} {
		r := core.Receipt{ID: "m1234", To: recipient, Summary: "导出完成", Status: tc.state}
		got := agySendResult(r, details)
		if tc.status == "" {
			if got != details {
				t.Fatal(got)
			}
			continue
		}
		public, private, ok := strings.Cut(got, "\n\nTool details")
		want := "\n> **Cross Ping 发送提醒** · codex · cyclone: 导出完成 · " + tc.status
		if !ok || !strings.HasSuffix(public, want) || strings.Contains(public, recipient.Name) || strings.Contains(public, recipient.Ref) || strings.Contains(public, r.ID) || !strings.HasSuffix(private, details) {
			t.Fatal(got)
		}
	}
}

func TestDirectoryKeepsPreviouslyQualifiedAddress(t *testing.T) {
	testenv.New(t)
	// Older parties may still carry the device prefix in Name.
	p := core.Party{Remote: true, Host: "current", Name: "previous/worker", Provider: "codex", NoticeName: "cyclone", Ref: "123456"}
	s := Server{Backend: &fakeBackend{self: store.Session{Session: "self"}, remote: p}}
	result := toolCall(t, s, "list_agents", map[string]any{}, nil)
	got := result.Content[0].Text
	if result.IsError || !strings.Contains(got, "previous/worker [123456] · codex · Remote · Notice label: codex · cyclone") || strings.Contains(got, "current/previous/") || strings.Contains(got, "@current") {
		t.Fatal(result)
	}
}

func TestAgyRemoteSendNoticeUsesReceipt(t *testing.T) {
	testenv.New(t)
	to := core.Party{Remote: true, Host: "workstation", Provider: "codex", Name: "codex.review.cyclone", NoticeName: "cyclone", Ref: "abc123"}
	if got := agySendResult(core.Receipt{To: to, Summary: "File review", Status: store.Pending}, "details"); got != "details" {
		t.Fatal("notice without a receipt", got)
	}
	feishuBridge := &store.Transport{Kind: store.TransportFeishuBridge}
	for _, tc := range []struct {
		state, status string
		postedAt      int64
		transport     *store.Transport
	}{
		{store.Pending, "已在本地排队，等待远端确认", 0, nil}, {store.Pending, "已发布到 Slack，等待远端确认", 123, nil}, {store.Accepted, "远端 cross-ping 已接收", 123, nil}, {store.Unconfirmed, "投递结果未确认", 0, nil}, {store.Undeliverable, "未能投递", 0, nil},
		{store.Pending, "已发布到飞书，等待远端确认", 123, feishuBridge}, {store.Posted, "已发布到飞书", 123, feishuBridge}, {store.Posted, "已发布到 Slack", 123, &store.Transport{Kind: store.TransportSlack}},
	} {
		r := core.Receipt{ID: "m1234", To: to, Summary: "Review ready", Status: tc.state, PostedAt: tc.postedAt, Transport: tc.transport}
		details := "Recipient address: " + core.Address(to) + "\nMessage id: " + r.ID
		notice, private, ok := strings.Cut(agySendResult(r, details), "\n\nTool details")
		if !ok || !strings.HasSuffix(notice, "\n> **Cross Ping 发送提醒** · codex · cyclone: Review ready · "+tc.status) || strings.Contains(notice, to.Host) || strings.Contains(notice, r.ID) || !strings.HasSuffix(private, details) {
			t.Fatalf("%s: %s %s", tc.state, notice, private)
		}
	}
}

func TestAttachmentCatalogBoundaries(t *testing.T) {
	for _, supported := range []bool{false, true} {
		defs := platformTools(supported)
		var external, save *tool
		for i := range defs {
			switch defs[i].Name {
			case "save_attachments":
				save = &defs[i]
			case "share_files":
				external = &defs[i]
			case "send_message":
				p := defs[i].InputSchema
				_, files := p.Properties["attachments"]
				_, source := p.Properties["source"]
				if files != supported || source || !slices.Contains(p.Required, "summary") || slices.Contains(p.Required, "message") == supported {
					t.Fatal(p)
				}
			}
		}
		if (external != nil) != supported || (save != nil) != supported {
			t.Fatal(defs)
		}
		if save != nil && (save.Annotations.ReadOnly || len(save.InputSchema.Properties) != 2 || !slices.Contains(save.InputSchema.Required, "session_id")) {
			t.Fatal(save)
		}
		if external != nil && (external.Annotations.ReadOnly || external.InputSchema.Properties["paths"].MinItems != 1 || external.InputSchema.Properties["paths"].MaxItems != 8 || !slices.Contains(external.InputSchema.Required, "summary") || !strings.Contains(external.Description, "explicitly asks")) {
			t.Fatal(external)
		}
	}
}

// Simulate a hint that identifies a live session, but no host proof for that ID.
type unverifiedFileSender struct{ *fakeBackend }

func (b unverifiedFileSender) Identify(id *string) (store.Session, error) {
	if id != nil {
		return store.Session{}, errors.New("host could not verify the session")
	}
	return b.self, nil
}

func TestFileToolRequiresHostProof(t *testing.T) {
	e := testenv.New(t)
	b := unverifiedFileSender{&fakeBackend{self: store.Session{Session: "sender"}, remote: core.Party{Remote: true, AcceptsAttachments: true}}}
	s := Server{Backend: b}
	for _, tc := range []struct{ name, param string }{{"send_message", "attachments"}, {"share_files", "paths"}} {
		r := toolCall(t, s, tc.name, map[string]any{"to": "remote", "summary": "File", "message": "text", tc.param: []string{filepath.Join(e.Root, "proof.txt")}}, nil)
		if !r.IsError || !strings.Contains(r.Content[0].Text, "host could not verify") || len(b.sends) != 0 {
			t.Fatal(r, b.sends)
		}
	}
}
