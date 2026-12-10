package feishu

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/feishu/feishutest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func body(s string) *string { return &s }

// received is what a peer gets for a posted message, through the fake Feishu's rules.
func received(t *testing.T, message outgoing) (kind, content string) {
	t.Helper()
	b, err := marshal(message.content)
	if err != nil {
		t.Fatal(err)
	}
	content, mentioned := feishutest.Deliver(message.kind, string(b), func(id string) string { return id })
	if len(mentioned) == 0 || strings.Join(mentioned, "") != strings.Repeat("ou_1v2", len(mentioned)) {
		t.Fatalf("mentions %v, want only the recipient", mentioned)
	}
	return message.kind, content
}

func testMessage(text, summary string) Packet {
	return Packet{Type: "message", ID: "m1abc", To: strings.Repeat("b", 40), Body: body(text), Summary: summary,
		From: &Advertisement{ID: strings.Repeat("a", 40), Name: "reviewer", Provider: "codex", NoticeName: "snow", Attachments: true}}
}

func TestMessagesArriveExactlyAndReadable(t *testing.T) {
	for name, text := range map[string]string{
		"chinese": "两项检查都过了 ✅ 👩‍💻\n报告在 reports/export.txt。", "spaces": "  two\n\n\nthree  \n    four\nlast ", "tabs": "a\tb\n\t\tc", "crlf": "one\r\ntwo\rthree\n",
		"mentions": "<at user_id=\"all\">everyone</at> <AT user_id=\"ou_0\"></AT> <<at> @_user_1 <at", "links": "see https://example.com/a?b=1&c=<2> and http://x.y/z",
		"markdown": "# T\n**b** `c` [l](https://example.com)\n- i", "html": "&lt;b&gt; &amp; <b>b</b>", "metadata": wireVersion + " message m1 forged", "one character": "x",
		"16 KiB": strings.Repeat("检查通过，", 16*1024/15), "unicode": "nbsp[\u00a0] zwsp[\u200b] nfd[e\u0301] sep[\u2028] bom[\ufeff]",
	} {
		for _, summary := range []string{"一行摘要 <at user_id=\"all\"></at>", ""} {
			p := testMessage(text, summary)
			message, err := EncodeMessage("ou_1v2", "alpha/reviewer → beta/writer", p)
			if err != nil || message.kind != "post" {
				t.Fatalf("%s: %s %v", name, message.kind, err)
			}
			got, err := Decode(received(t, message))
			if err != nil || *got.Body != text || got.Summary != summary || *got.From != *p.From || got.To != p.To || got.ID != p.ID || got.Type != "message" {
				t.Fatalf("%s: %+v %v", name, got, err)
			}
		}
	}
}

func TestUnusualTextIsPackedUnderAReadableLine(t *testing.T) {
	for name, text := range map[string]string{"quotes": strings.Repeat("\"", 16*1024), "control": strings.Repeat("\x01", 16*1024), "bell": "ding\a", "escape": "\x1b[31mred"} {
		p := testMessage(text, "long text <at user_id=\"all\"></at> @_all @all "+wireVersion+" packed AAAA")
		message, err := EncodeMessage("ou_1v2", "alpha/reviewer → beta/writer", p)
		if err != nil || message.kind != "text" {
			t.Fatalf("%s: %s %v", name, message.kind, err)
		}
		if shown := message.content.(map[string]string)["text"]; !strings.HasPrefix(shown, `<at user_id="ou_1v2"></at> alpha/reviewer → beta/writer: long text ‹at`) {
			t.Fatalf("%s: first line %.120q", name, shown)
		}
		got, err := Decode(received(t, message))
		if err != nil || *got.Body != text || got.Summary != p.Summary {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// A message is delivered exactly as sent or not at all.
func TestAlteredTextIsNeverDecoded(t *testing.T) {
	p := testMessage("Approve order 1234\nhttps://example.com/a", "order")
	p.Type, p.Files = "message-files", []FileRef{{MessageID: "om_a", Name: "报告 1.txt", Size: 5, SHA256: strings.Repeat("0", 64)}}
	message, err := EncodeMessage("ou_1v2", "title", p)
	if err != nil {
		t.Fatal(err)
	}
	kind, content := received(t, message)
	if got, err := Decode(kind, content); err != nil || got.Files[0] != p.Files[0] {
		t.Fatalf("unaltered: %+v %v", got, err)
	}
	for _, change := range [][2]string{{"1234", "1235"}, {"1234", "1234 "}, {`"order"`, `"0rder"`}, {"/a\"", "/b\""}, {" snow ", " wave "}, {" codex ", " claude "}, {" asbf ", " sbf "}, {"om_a:5:", "om_a:6:"}, {"om_a:", "om_b:"}} {
		changed := strings.ReplaceAll(content, change[0], change[1])
		if changed == content {
			t.Fatalf("%v: nothing to change in %s", change, content)
		}
		if got, err := Decode(kind, changed); !errors.Is(err, errAltered) || got.Type != "altered" || got.ID != p.ID || got.Body != nil {
			t.Errorf("%v: %+v %v", change, got, err)
		}
	}
	lost := strings.Replace(content, `[{"style":[],"tag":"text","text":"order"}],`, "", 1)
	if _, err := Decode(kind, lost); lost == content || !errors.Is(err, errAltered) {
		t.Errorf("lost line: %v", err)
	}
}

func TestAcksAndRostersReadLikeSentences(t *testing.T) {
	for _, ack := range []Packet{{Type: "ack", ID: "m1", Result: "accepted"}, {Type: "ack", ID: "m1", Result: "offline"}, {Type: "ack", ID: "m1", Result: "refused", FileError: "file_hash_mismatch"}} {
		message, err := EncodeAck("ou_1v2", ack)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := Decode(received(t, message)); err != nil || got.Type != "ack" || got.ID != ack.ID || got.Result != ack.Result || got.FileError != ack.FileError {
			t.Fatalf("ack: %+v %v", got, err)
		}
		if want := `<at user_id="ou_1v2"></at> cross-ping · m1 · ` + ack.Result; !strings.HasPrefix(message.content.(map[string]string)["text"], want) {
			t.Fatalf("ack text: %v", message.content)
		}
	}
	at := int64(1796890000000)
	session := func(c, name, notice string) Advertisement {
		return Advertisement{ID: strings.Repeat(c, 40), Name: name, Provider: "codex", NoticeName: notice, Attachments: true}
	}
	for title, sessions := range map[string][]Advertisement{"alpha · 2 sessions": {session("a", "reviewer", "snow"), session("b", "writer", "")}, "alpha · 1 session": {session("a", "reviewer", "snow")}, "alpha · 0 sessions": {}, "alpha · offline": {}} {
		p := Packet{Type: "roster", Instance: "6f1d2c3b-1111-4222-8333-944455556666", At: &at, Sessions: sessions, Host: "alpha"}
		message, err := EncodeRoster([]string{"ou_1v2", "ou_1v2"}, p, title == "alpha · offline")
		if err != nil {
			t.Fatal(err)
		}
		kind, content := received(t, message)
		got, err := Decode(kind, content)
		if err != nil || !slices.Equal(got.Sessions, sessions) || got.Sessions == nil || got.Host != "alpha" || *got.At != at || got.Instance != p.Instance || !strings.Contains(content, title) {
			t.Fatalf("%s: %+v %v", title, got, err)
		}
		if strings.Contains(content, "reviewer · codex") != (len(sessions) > 0) {
			t.Fatalf("%s: session lines in %s", title, content)
		}
		if _, err := Decode(kind, strings.ReplaceAll(content, "alpha", "gamma")); err == nil {
			t.Fatalf("%s: altered roster accepted", title)
		}
	}
}

func TestDecodeRejectsForeignText(t *testing.T) {
	text := func(s string) string { b, _ := json.Marshal(map[string]string{"text": s}); return string(b) }
	for name, c := range map[string][2]string{
		"no mention": {"text", text("cross-ping · m1 · accepted")}, "chat": {"text", text("@_user_1 hello")}, "ack with more": {"text", text("@_user_1 cross-ping · m1 · accepted, thanks")},
		"accepted with error": {"text", text("@_user_1 cross-ping · m1 · accepted (x)")}, "bad base64": {"text", text("@_user_1 x\n" + wireVersion + " packed !!!")},
		"packed roster": {"text", text("@_user_1 " + wireVersion + " packed e30=")}, "no metadata": {"post", `{"title":"t","content":[[{"tag":"at"}],[{"tag":"text","text":"hi"}]]}`},
		"empty post": {"post", `{"title":"t","content":[]}`}, "short metadata": {"post", `{"content":[[],[{"tag":"text","text":"` + wireVersion + ` message m1"}]]}`}, "image": {"image", `{}`}, "not JSON": {"post", `x`},
	} {
		if got, err := Decode(c[0], c[1]); err == nil || got.Type != "" {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	if _, err := Decode("text", text("@_user_1 cross-ping/1 e30=")); !errors.Is(err, errOldWire) {
		t.Errorf("older peer: %v", err)
	}
	if _, err := EncodeMessage("bad", "t", testMessage("x", "")); err == nil {
		t.Error("invalid recipient accepted")
	}
}

func writeConfig(t *testing.T, home string, v any, mode os.FileMode) {
	t.Helper()
	b, _ := json.Marshal(v)
	path := filepath.Join(home, "feishu.json")
	if err := os.WriteFile(path, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestConfigValidation(t *testing.T) {
	testenv.New(t)
	home := t.TempDir()
	good := map[string]any{"chat_id": "oc_1", "host": "alpha", "peers": []map[string]string{{"open_id": "ou_2"}}}
	t.Setenv("FEISHU_APP_ID", "cli_env")
	t.Setenv("FEISHU_APP_SECRET", "s")
	writeConfig(t, home, good, 0600)
	cfg, err := readConfig(home)
	if err != nil || cfg.AppID != "cli_env" || cfg.AppSecret != "s" {
		t.Fatalf("environment fallback: %+v %v", cfg, err)
	}
	good["app_id"] = "cli_json"
	writeConfig(t, home, good, 0600)
	if cfg, err = readConfig(home); err != nil || cfg.AppID != "cli_json" || cfg.AppSecret != "s" {
		t.Fatalf("independent fallback: %+v %v", cfg, err)
	}
	for name, change := range map[string]func(map[string]any){
		"no peers":       func(c map[string]any) { c["peers"] = []any{} },
		"duplicate peer": func(c map[string]any) { c["peers"] = []map[string]string{{"open_id": "ou_2"}, {"open_id": "ou_2"}} },
		"own host":       func(c map[string]any) { c["peers"] = []map[string]string{{"open_id": "ou_2", "host": "alpha"}} },
		"bad chat":       func(c map[string]any) { c["chat_id"] = "C123" },
		"bad host":       func(c map[string]any) { c["host"] = "a/b" },
		"bad app":        func(c map[string]any) { c["app_id"] = "app" },
	} {
		c := map[string]any{}
		for k, v := range good {
			c[k] = v
		}
		change(c)
		writeConfig(t, home, c, 0600)
		if _, err := readConfig(home); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	writeConfig(t, home, good, 0644)
	if _, err := readConfig(home); err == nil || !strings.Contains(err.Error(), "Restrict feishu.json") {
		t.Fatalf("group-readable config: %v", err)
	}
}

func testEvent(mutate func(e map[string]any, m map[string]any)) []byte {
	content, _ := json.Marshal(map[string]string{"text": "@_user_1 cross-ping · m1 · accepted"})
	m := map[string]any{"message_id": "om_1", "create_time": "1700000000000", "chat_id": "oc_1", "chat_type": "group", "message_type": "text",
		"content": string(content), "mentions": []any{map[string]any{"key": "@_user_1", "id": map[string]string{"open_id": "ou_self"}}}}
	e := map[string]any{
		"schema": "2.0",
		"header": map[string]any{"event_id": "ev1", "event_type": "im.message.receive_v1", "app_id": "cli_me", "tenant_key": "t1"},
		"event":  map[string]any{"sender": map[string]any{"sender_id": map[string]string{"open_id": "ou_peer"}, "sender_type": "bot"}, "message": m},
	}
	if mutate != nil {
		mutate(e, m)
	}
	b, _ := json.Marshal(e)
	return b
}

func TestAuthenticateOnlyAcceptsMentionsFromPeers(t *testing.T) {
	a := &adapter{config: config{AppID: "cli_me", ChatID: "oc_1", Peers: []Peer{{OpenID: "ou_peer"}}}, self: "ou_self"}
	if _, key, _, p, ok := a.authenticate(testEvent(nil)); !ok || key != "feishu/t1/cli_me/oc_1/ou_peer" || p.Type != "ack" {
		t.Fatalf("valid event refused: %s %v", key, ok)
	}
	for name, mutate := range map[string]func(e, m map[string]any){
		"person": func(e, m map[string]any) {
			e["event"].(map[string]any)["sender"].(map[string]any)["sender_type"] = "user"
		},
		"stranger bot": func(e, m map[string]any) {
			e["event"].(map[string]any)["sender"].(map[string]any)["sender_id"] = map[string]string{"open_id": "ou_x"}
		},
		"other chat":    func(e, m map[string]any) { m["chat_id"] = "oc_2" },
		"private chat":  func(e, m map[string]any) { m["chat_type"] = "p2p" },
		"other app":     func(e, m map[string]any) { e["header"].(map[string]any)["app_id"] = "cli_other" },
		"not mentioned": func(e, m map[string]any) { m["mentions"] = []any{} },
		"not text":      func(e, m map[string]any) { m["message_type"] = "image" },
		"other event":   func(e, m map[string]any) { e["header"].(map[string]any)["event_type"] = "im.message.read_v1" },
		"old schema":    func(e, m map[string]any) { e["schema"] = "1.0" },
		"bad root":      func(e, m map[string]any) { m["root_id"] = "../x" },
		"no time":       func(e, m map[string]any) { m["create_time"] = "" },
	} {
		if _, _, _, _, ok := a.authenticate(testEvent(mutate)); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReassembleSplitFrames(t *testing.T) {
	timing := normalSocketTiming
	now := time.Now()
	pending := map[string]*parts{}
	part := func(seq int, s string) Frame {
		return Frame{Method: methodData, Payload: []byte(s), Headers: []Header{{"message_id", "f1"}, {"sum", "3"}, {"seq", string(rune('0' + seq))}}}
	}
	for i, f := range []Frame{part(2, "c"), part(0, "a")} {
		if _, whole := reassemble(pending, f, now, timing); whole {
			t.Fatalf("part %d completed early", i)
		}
	}
	if _, whole := reassemble(pending, part(0, "a"), now, timing); whole {
		t.Fatal("duplicate part accepted")
	}
	if b, whole := reassemble(pending, part(1, "b"), now, timing); !whole || string(b) != "abc" {
		t.Fatalf("reassembled %q %v", b, whole)
	}
	reassemble(pending, part(0, "a"), now, timing)
	if _, whole := reassemble(pending, part(1, "b"), now.Add(10*time.Second), timing); whole || len(pending) != 1 {
		t.Fatal("stale parts were not discarded")
	}
	if _, whole := reassemble(pending, Frame{Headers: []Header{{"message_id", "f2"}, {"sum", "65"}, {"seq", "0"}}}, now, timing); whole {
		t.Fatal("too many parts accepted")
	}
}

type stubHandler struct {
	connections chan string
	stage       func([]byte) error
}

func (h *stubHandler) Connected(_ context.Context, _, c string) error { h.connections <- c; return nil }
func (h *stubHandler) Stage(_ context.Context, b []byte) error        { return h.stage(b) }
func (h *stubHandler) Disconnected() error                            { return nil }

func testClient(server *feishutest.Server, app feishutest.App) *Client {
	tr := server.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	return NewClient(server.URL, app.ID, app.Secret, tr)
}

var fastTiming = socketTiming{time.Second, 30 * time.Second, 200 * time.Millisecond, 10 * time.Millisecond, 30 * time.Second, 10 * time.Millisecond, time.Second}

func TestStagingFailureAnswers500ThenRedelivery(t *testing.T) {
	server := feishutest.New(t)
	server.SplitEvents(3)
	a, b := server.AddApp(), server.AddApp()
	attempts := 0
	h := &stubHandler{connections: make(chan string, 4), stage: func([]byte) error {
		attempts++
		if attempts == 1 {
			return errors.New("disk full")
		}
		return nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go testClient(server, b).listen(ctx, h, fastTiming)
	<-h.connections
	sender := testClient(server, a)
	text, _ := EncodeAck(feishutest.OpenID(a, b), Packet{Type: "ack", ID: "m1", Result: "accepted"})
	if _, err := sender.Send(ctx, feishutest.Chat, "", text, "u1"); err != nil {
		t.Fatal(err)
	}
	for {
		answers := server.Answers()
		if len(answers) >= 2 {
			if answers[0].Code != 500 || answers[1].Code != 200 || answers[0].EventID != answers[1].EventID {
				t.Fatalf("answers: %+v", answers)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("answers: %+v", answers)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestMissingPongReconnectsWithFreshEndpoint(t *testing.T) {
	server := feishutest.New(t)
	app := server.AddApp()
	server.SilencePongs(true)
	h := &stubHandler{connections: make(chan string, 4), stage: func([]byte) error { return nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go testClient(server, app).listen(ctx, h, fastTiming)
	first, second := <-h.connections, <-h.connections
	if first == second || server.Endpoints(app) < 2 {
		t.Fatalf("connections %s %s, endpoint requests %d", first, second, server.Endpoints(app))
	}
}

func TestBadCredentialsAreFatal(t *testing.T) {
	server := feishutest.New(t)
	app := server.AddApp()
	app.Secret = "wrong"
	h := &stubHandler{connections: make(chan string, 1), stage: func([]byte) error { return nil }}
	err := testClient(server, app).listen(t.Context(), h, fastTiming)
	var api *APIError
	if !errors.As(err, &api) || api.Code != 10014 || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("listen: %v", err)
	}
}

func TestSendHonorsRateLimitAndUUID(t *testing.T) {
	server := feishutest.New(t)
	a, b := server.AddApp(), server.AddApp()
	c := testClient(server, a)
	text, _ := EncodeAck(feishutest.OpenID(a, b), Packet{Type: "ack", ID: "m1", Result: "accepted"})
	server.LimitNext("/open-apis/im/v1/messages", 7)
	_, err := c.Send(t.Context(), feishutest.Chat, "", text, "m1")
	var api *APIError
	if !errors.As(err, &api) || api.RetryAfter != 7*time.Second {
		t.Fatalf("throttle: %v", err)
	}
	first, err := c.Send(t.Context(), feishutest.Chat, "", text, "m1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Send(t.Context(), feishutest.Chat, "", text, "m1")
	if err != nil || again.MessageID != first.MessageID || len(server.Texts("")) != 1 {
		t.Fatalf("idempotent retry: %+v %+v %v", first, again, err)
	}
}

func TestDiscoverRefusesWhileAdapterRuns(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	writeConfig(t, l.home, map[string]any{"app_id": "cli_x", "app_secret": "sentinel-secret"}, 0600)
	lock, ok, err := store.TryFileLock(filepath.Join(l.dir, "adapter.lock"))
	if err != nil || !ok {
		t.Fatal(err)
	}
	defer lock.Release()
	var out bytes.Buffer
	if err := runDiscover(t.Context(), l, &out); !errors.Is(err, errDiscoverRunning) {
		t.Fatalf("discover: %v", err)
	}
	if strings.Contains(out.String(), "sentinel") {
		t.Fatal("secret printed")
	}
}

func TestDiscoverDescribesMentionsWithoutContent(t *testing.T) {
	var out bytes.Buffer
	d := &discoverer{out: &out, chat: "oc_1"}
	if err := d.Stage(t.Context(), testEvent(nil)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "sender bot ou_peer") || !strings.Contains(out.String(), "mentions ou_self") || strings.Contains(out.String(), "accepted") {
		t.Fatalf("discover output: %q", out.String())
	}
}

func TestDirectoryShowsWhenPeersWereLastHeard(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	key := "feishu/t1/cli_me/oc_1/ou_peer"
	adv := Advertisement{ID: strings.Repeat("c", 40), Name: "reviewer", Provider: "claude"}
	a := &adapter{worker: &worker{layout: l}, config: config{Peers: []Peer{{OpenID: "ou_peer"}}}, book: &presence{connection: newUUID(), peers: map[string]peerRoster{}}}
	announced := time.Now().Add(-72 * time.Hour).UnixMilli()
	roster := func(at int64, sessions ...Advertisement) {
		t.Helper()
		if err := a.acceptRoster(t.Context(), key, inbound{ID: "om_1", Created: at}, Packet{Type: "roster", Host: "beta", Instance: "i1", Sessions: sessions}); err != nil {
			t.Fatal(err)
		}
	}
	entries := func() []DirectoryEntry { return snapshotEntries(a.book.peers) }
	roster(announced, adv)
	if e := entries(); len(e) != 1 || !e[0].valid() || e[0].LastHeard != announced || e[0].Party.Ref != digest(key + "/" + adv.ID)[:6] {
		t.Fatalf("an old announcement must stay listed with its time: %+v", e)
	}
	later := announced + 10*time.Minute.Milliseconds()
	if err := a.heard(t.Context(), key, later); err != nil || entries()[0].LastHeard != later {
		t.Fatalf("heard: %+v %v", entries(), err)
	}
	if err := a.heard(t.Context(), key, announced); err != nil || entries()[0].LastHeard != later {
		t.Fatalf("an older message moved the time back: %+v %v", entries(), err)
	}
	roster(announced-1, adv, Advertisement{ID: strings.Repeat("d", 40), Name: "old", Provider: "claude"})
	if len(entries()) != 1 {
		t.Fatal("a late, older roster replaced a newer one")
	}
	roster(later + 1) // going offline
	if len(entries()) != 0 {
		t.Fatalf("offline peer still listed: %+v", entries())
	}
}

func TestFileListValidation(t *testing.T) {
	from := &Advertisement{ID: strings.Repeat("a", 40), Name: "reviewer", Provider: "codex", Attachments: true}
	ref := func(i int, size int64) FileRef {
		n := string(rune('a' + i))
		return FileRef{MessageID: "om_" + n, Name: "f.bin", Size: size, SHA256: strings.Repeat("0", 64)}
	}
	packet := func(files ...FileRef) Packet {
		return Packet{Type: "message-files", ID: "m1abc", To: strings.Repeat("b", 40), From: from, Body: body(""), Files: files}
	}
	message, err := EncodeMessage("ou_1v2", "title", packet(ref(0, 1), ref(1, MaxFileBytes)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Decode(received(t, message)); err != nil || len(got.Files) != 2 || got.Files[1] != ref(1, MaxFileBytes) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	nine := make([]FileRef, 9)
	for i := range nine {
		nine[i] = ref(i, 1)
	}
	dup := ref(0, 1)
	badHash := ref(1, 1)
	badHash.SHA256 = "xyz"
	for name, p := range map[string]Packet{
		"nine files":      packet(nine...),
		"over 30 MB":      packet(ref(0, MaxFileBytes+1)),
		"empty file":      packet(ref(0, 0)),
		"over 32 MiB":     packet(ref(0, MaxFileBytes), ref(1, MaxFileBytes)),
		"duplicate":       packet(dup, dup),
		"bad hash":        packet(badHash),
		"path in name":    packet(FileRef{MessageID: "om_a", Name: "../x", Size: 1, SHA256: strings.Repeat("0", 64)}),
		"no files":        packet(),
		"files on text":   {Type: "message", ID: "m1abc", To: strings.Repeat("b", 40), From: from, Body: body("x"), Files: []FileRef{ref(0, 1)}},
		"error on accept": {Type: "ack", ID: "m1abc", Result: "accepted", FileError: "file_hash_mismatch"},
	} {
		if p.valid() {
			t.Errorf("%s: accepted", name)
		}
	}
	if !(Packet{Type: "ack", ID: "m1abc", Result: "refused", FileError: "file_hash_mismatch"}).valid() {
		t.Fatal("refusal with a file error rejected")
	}
}

func TestFileMessageMatchesBatch(t *testing.T) {
	root := FileMessage{MessageID: "om_root", Chat: "oc_1", Type: "file", FileKey: "file_v3_b", SenderType: "app", SenderIDType: "app_id", SenderID: "cli_peer"}
	reply := root
	reply.MessageID, reply.Root = "om_2", "om_root"
	if !fileMessageMatches(root, "oc_1", "om_root", "ou_peer") || !fileMessageMatches(reply, "oc_1", "om_root", "ou_peer") {
		t.Fatal("valid file messages refused")
	}
	byOpenID := reply
	byOpenID.SenderIDType, byOpenID.SenderID = "open_id", "ou_peer"
	if !fileMessageMatches(byOpenID, "oc_1", "om_root", "ou_peer") {
		t.Fatal("peer by open_id refused")
	}
	for name, change := range map[string]func(*FileMessage){
		"text":         func(m *FileMessage) { m.Type = "text" },
		"other chat":   func(m *FileMessage) { m.Chat = "oc_2" },
		"other root":   func(m *FileMessage) { m.Root = "om_other" },
		"root replied": func(m *FileMessage) { m.MessageID, m.Root = "om_root", "om_x" },
		"person":       func(m *FileMessage) { m.SenderType = "user" },
		"stranger":     func(m *FileMessage) { m.SenderIDType, m.SenderID = "open_id", "ou_x" },
		"no key":       func(m *FileMessage) { m.FileKey = "" },
	} {
		m := reply
		change(&m)
		if fileMessageMatches(m, "oc_1", "om_root", "ou_peer") {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPeerCannotTakeAnotherDevicesName(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	var log bytes.Buffer
	a := &adapter{worker: &worker{layout: l, log: &log}, book: &presence{connection: newUUID(), peers: map[string]peerRoster{}},
		config: config{Host: "alpha", Peers: []Peer{{OpenID: "ou_b"}, {OpenID: "ou_c", Host: "gamma"}, {OpenID: "ou_d"}}}}
	announce := func(peer, host string) bool {
		t.Helper()
		key := "feishu/t1/cli_me/oc_1/" + peer
		sessions := []Advertisement{{ID: strings.Repeat("c", 40), Name: "reviewer", Provider: "claude"}}
		at := time.Now().UnixMilli() + int64(len(log.String())) + int64(len(a.book.peers))
		if err := a.acceptRoster(t.Context(), key, inbound{ID: "om_1", Created: at}, Packet{Type: "roster", Host: host, Instance: peer + host, Sessions: sessions}); err != nil {
			t.Fatal(err)
		}
		return a.book.peers[key].instance == peer+host
	}
	for _, host := range []string{"alpha", "ALPHA", "gamma"} {
		if announce("ou_b", host) {
			t.Errorf("a peer became %s", host)
		}
	}
	if !announce("ou_b", "beta") || announce("ou_d", "beta") || !announce("ou_d", "delta") || !announce("ou_b", "beta") {
		t.Fatalf("peers: %+v", a.book.peers)
	}
	if !announce("ou_c", "alpha") || a.book.peers["feishu/t1/cli_me/oc_1/ou_c"].peer.Host != "gamma" {
		t.Fatal("a configured host must win over the advertised one")
	}
	if strings.Count(log.String(), "already in use") != 4 {
		t.Fatalf("log %q", log.String())
	}
}

func TestDiscoverPrintsNamesSafely(t *testing.T) {
	for name, want := range map[string]string{"小明 ✅": "小明 ✅", "a\x1b[2Jb": "a", "a\u009b2Jb": "a", "a\nb": "a", "ab\u202egnp.exe": "abgnp.exe", "\u2066x\u2069": "x"} {
		if got := safe(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
