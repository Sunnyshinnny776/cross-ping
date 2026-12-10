//go:build darwin || linux

package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack/slacktest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func TestDownloadChecks(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		bytesRead  bool
	}{
		{"valid", "", true}, {"different owner", "invalid_file_owner_or_type", false}, {"different ID", "invalid_file_owner_or_type", false},
		{"external file", "invalid_file_owner_or_type", false}, {"wrong channel", "file_share_not_visible", false},
		{"wrong parent", "file_share_not_visible", false}, {"not a root", "file_share_not_visible", false},
		{"bad URL", "untrusted_slack_file_url", false}, {"redirect", "file_transfer_failed", true},
		{"unsafe name", "invalid_attachment_name_or_directory", false}, {"oversized", "attachment_too_large", false},
		{"stream too long", "file_size_mismatch", true}, {"stream too short", "file_size_mismatch", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := configured(t)
			const parent = "1700000000.000001"
			var downloads atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer xoxb-test" {
					t.Error("bad metadata/download auth")
				}
				switch r.URL.Path {
				case "/api/files.info":
					if r.Method != "GET" || r.URL.Query().Get("file") != "F1" {
						t.Error("bad files.info request")
					}
					size := int64(2)
					f := slackFile{ID: "F1", Name: "a.txt", Size: &size, User: "U2", BotID: "B2", Mode: "hosted", Download: "https://files.slack.com/p"}
					channel := "C1"
					share := fileShare{TS: parent}
					switch tc.name {
					case "different owner":
						f.User = "U3"
					case "different ID":
						f.ID = "F2"
					case "external file":
						f.External = true
					case "wrong channel":
						channel = "C2"
					case "wrong parent":
						share.TS = "1700000001.100001"
					case "not a root":
						share.Thread = parent
						share.TS = "1700000001.100001"
					case "bad URL":
						f.Download = "https://not-slack.invalid/file"
					case "unsafe name":
						f.Name = "../outside"
					case "oversized":
						*f.Size = 33 << 20
					}
					f.Shares = map[string]map[string][]fileShare{"private": {channel: {share}}}
					json.NewEncoder(w).Encode(map[string]any{"ok": true, "file": f})
				case "/p":
					downloads.Add(1)
					if tc.name == "redirect" {
						http.Redirect(w, r, "/unexpected", http.StatusFound)
						return
					}
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					data := "ok"
					if tc.name == "stream too long" {
						data += "!"
					}
					if tc.name == "stream too short" {
						data = "o"
					}
					io.WriteString(w, data)
				default:
					t.Error("followed redirect or contacted unexpected endpoint")
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			a := adapter{worker: &worker{layout: l}, client: NewClient(s.URL+"/api", "xapp-test", "xoxb-test", slacktest.FileTransport(s.URL, s.Client().Transport))}
			mid := "s" + strings.Repeat("a", 40)
			paths, err := a.downloadFiles(t.Context(), stagedEvent{Day: "2026-12-03", Event: messageEvent{TS: parent}}, Peer{Channel: "C1", UserID: "U2", BotID: "B2"}, []string{"F1"}, mid, parent, true)
			if tc.code == "" {
				if err != nil || len(paths) != 1 {
					t.Fatal(paths, err)
				}
			} else if !errors.Is(err, fileProblem(tc.code)) || paths != nil {
				t.Fatalf("want %s, got %v %v", tc.code, paths, err)
			}
			if (downloads.Load() > 0) != tc.bytesRead {
				t.Fatalf("unexpected downloads %d", downloads.Load())
			}
			if tc.code != "" {
				_, e := os.Stat(filepath.Join(l.home, "var", "attachments", "2026-12-03", mid))
				if !errors.Is(e, os.ErrNotExist) {
					t.Fatal("published an invalid batch", e)
				}
			}
		})
	}
}

func TestFileURLBoundary(t *testing.T) {
	for _, u := range []string{"http://files.slack.com/f", "https://foo.files.slack.com/f", "https://files.slack.com.evil.invalid/f", "https://user@files.slack.com/f", "https://files.slack.com:8443/f"} {
		if trustedFileURL(u) {
			t.Fatalf("trusted %s", u)
		}
	}
	if !trustedFileURL("https://files.slack.com:443/f?sig=test") {
		t.Fatal("normal signed file URL rejected")
	}
}

func TestOrdinaryBotCompletionRecovery(t *testing.T) {
	l := configured(t)
	server := slacktest.New(t)
	me, bot := server.AddApp(), server.AddApp()
	client := func(app slacktest.App) *Client {
		return NewClient(server.URL+"/api", app.AppToken, app.BotToken, slacktest.FileTransport(server.URL, server.Client().Transport))
	}
	p := Peer{Channel: "C1", Name: "review-bot", BotID: bot.BotID, UserID: bot.UserID}
	key, _ := PeerKey("T1", me.BotID, p.Channel, bot.BotID, bot.UserID)
	a := adapter{worker: &worker{layout: l}, identity: Identity{TeamID: "T1", UserID: me.UserID, BotID: me.BotID}, client: client(me), online: store.Online, book: &presence{peers: map[string]peerRoster{key: {peer: p, explicit: true}}}}
	sender, err := store.Upsert(store.Registration{ID: "operator", Provider: "claude", Status: "idle", PreferredName: "operator", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file.txt")
	if err = os.WriteFile(file, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := core.Send(core.SendRequest{From: core.LocalParty(sender), To: botEntry(key, p.Name).Party, Attachments: []string{file}, AttachmentSource: core.SourceExternal, Summary: "external file"})
	if err != nil {
		t.Fatal(err)
	}
	server.LoseNextCompletion()
	a.drainOutbox(t.Context(), time.Now())
	state, _, err := store.ReadReceipt(r.ID)
	if err != nil || state.CompletingFilesAt == 0 {
		t.Fatal(state, err)
	}
	intent := state.CompletingFilesAt
	// An info throttle during reconciliation is not permission to complete again.
	server.LimitNext("files.info", 7)
	a.drainOutbox(t.Context(), time.Now().Add(10*time.Second))
	state, _, err = store.ReadReceipt(r.ID)
	if err != nil || state.CompletingFilesAt != intent || state.RetryAt <= time.Now().UnixMilli() {
		t.Fatal(state, err)
	}
	a.drainOutbox(t.Context(), time.Now().Add(20*time.Second))
	state, _, err = store.ReadReceipt(r.ID)
	if err != nil || state.Status != store.Posted || state.CompletingFilesAt != 0 || state.AckBy != 0 || state.Transport.Thread == "" {
		t.Fatal(state, err)
	}
	if n, c := server.FileCounts(); n != 1 || c != 1 {
		t.Fatalf("one-shot repeated %d %d", n, c)
	}

	// The same ordinary bot can open a file-only conversation with an addressed share.
	botClient := client(bot)
	id, err := botClient.upload(t.Context(), "in.txt", []byte("inbound"), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = botClient.completeFiles(t.Context(), []sharedID{{id, "in.txt"}}, "C1", "", "<@"+me.UserID+"> to operator"); err != nil {
		t.Fatal(err)
	}
	f, err := botClient.info(t.Context(), id, p)
	if err != nil {
		t.Fatal(err)
	}
	parent := f.sharedParent("C1", "", true)
	payload, err := json.Marshal(map[string]any{"type": "event_callback", "team_id": "T1", "event_id": "Ev1234", "event": map[string]any{
		"type": "message", "subtype": "file_share", "ts": parent, "channel": "C1", "bot_id": bot.BotID, "user": bot.UserID, "text": fmt.Sprintf("<@%s> to operator", me.UserID), "files": []map[string]string{{"id": id}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Stage(context.Background(), Envelope{Type: "events_api", ID: "envelope", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	a.drainEvents(t.Context(), time.Now())
	claim, msgs, err := store.ClaimInbox(sender.Session)
	if err != nil || len(msgs) != 1 || len(msgs[0].Attachments) != 1 || msgs[0].Body != "" {
		t.Fatalf("file-only inbox: %+v %v", msgs, err)
	}
	got, err := os.ReadFile(msgs[0].Attachments[0])
	if err != nil || string(got) != "inbound" {
		t.Fatal("ordinary share bytes", err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
}

func TestCompletionThrottleAndDisable(t *testing.T) {
	for _, bridge := range []bool{false, true} {
		t.Run(fmt.Sprintf("bridge=%t", bridge), func(t *testing.T) {
			l := configured(t)
			server := slacktest.New(t)
			me, other := server.AddApp(), server.AddApp()
			p := Peer{Channel: "C1", Name: "destination", BotID: other.BotID, UserID: other.UserID, Bridge: bridge}
			key, _ := PeerKey("T1", me.BotID, p.Channel, p.BotID, p.UserID)
			entry := Advertisement{ID: digest("remote-session"), Name: "session", Provider: "codex", Status: "idle", Attachments: true}
			to := botEntry(key, p.Name).Party
			if bridge {
				to = entryFor(key, p.Name, entry, time.Now().Add(time.Minute).UnixMilli()).Party
			}
			a := adapter{worker: &worker{layout: l}, identity: Identity{TeamID: "T1", UserID: me.UserID, BotID: me.BotID},
				client: NewClient(server.URL+"/api", me.AppToken, me.BotToken, slacktest.FileTransport(server.URL, server.Client().Transport)),
				book:   &presence{peers: map[string]peerRoster{key: {peer: p, explicit: true, expires: time.Now().Add(time.Minute).UnixMilli(), sessions: []Advertisement{entry}}}}}
			work := t.TempDir()
			from, err := store.Upsert(store.Registration{ID: "local", Provider: "claude", Status: "idle", Cwd: work})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(work, "note"), []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
			r, err := core.Send(core.SendRequest{From: core.LocalParty(from), To: to, Summary: "notes", Attachments: []string{"note"}})
			if err != nil {
				t.Fatal(err)
			}
			server.LimitNext("files.completeUploadExternal", 5)
			a.drainOutbox(t.Context(), time.Now())
			got, _, err := store.ReadReceipt(r.ID)
			if err != nil || got.CompletingFilesAt != 0 || got.RetryAt <= time.Now().UnixMilli() {
				t.Fatal("no safe retry after completion 429", got, err)
			}
			server.LoseNextCompletion()
			a.drainOutbox(t.Context(), time.UnixMilli(got.RetryAt+1))
			got, _, err = store.ReadReceipt(r.ID)
			if err != nil || got.CompletingFilesAt == 0 {
				t.Fatal("missing uncertain completion", got, err)
			}
			if err = store.SetEnabled(false, store.Options{}); err != nil {
				t.Fatal(err)
			}
			if err = store.AbandonAll("cross-ping is off."); err != nil {
				t.Fatal(err)
			}
			if err = CleanupEvents(t.Context()); err != nil {
				t.Fatal(err)
			}
			got, _, err = store.ReadReceipt(r.ID)
			if err != nil || got.Status != store.Unconfirmed {
				t.Fatal("disable outcome", got, err)
			}
			if _, err = os.Lstat(a.uploadPath(r.ID)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("retained upload progress after disable", err)
			}
			if n, c := server.FileCounts(); n != 1 || c != 1 {
				t.Fatal("unexpected upload or completion count", n, c)
			}
		})
	}
}

func TestFileRefusalACKIsDurable(t *testing.T) {
	l := configured(t)
	server := slacktest.New(t)
	me, sender, third := server.AddApp(), server.AddApp(), server.AddApp()
	client := func(app slacktest.App) *Client {
		return NewClient(server.URL+"/api", app.AppToken, app.BotToken, slacktest.FileTransport(server.URL, server.Client().Transport))
	}
	other := client(third)
	fid, err := other.upload(t.Context(), "note", []byte("private"), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = other.completeFiles(t.Context(), []sharedID{{fid, "note"}}, "C1", "", "third party"); err != nil {
		t.Fatal(err)
	}
	owner := Peer{Channel: "C1", BotID: third.BotID, UserID: third.UserID}
	f, err := other.info(t.Context(), fid, owner)
	if err != nil {
		t.Fatal(err)
	}
	parent := f.sharedParent("C1", "", true)
	to, err := store.Upsert(store.Registration{ID: "local", Provider: "claude", Status: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	p := Peer{Name: "sender", Channel: "C1", BotID: sender.BotID, UserID: sender.UserID, Bridge: true}
	key, _ := PeerKey("T1", me.BotID, "C1", sender.BotID, sender.UserID)
	a := adapter{worker: &worker{layout: l}, identity: Identity{TeamID: "T1", UserID: me.UserID, BotID: me.BotID}, client: client(me), online: store.Online, book: &presence{peers: map[string]peerRoster{key: {peer: p, explicit: true, expires: time.Now().Add(time.Minute).UnixMilli()}}}}
	body := ""
	packet := Packet{Type: "message-files", ID: "mforeign", To: digest(to.Session), From: &Advertisement{ID: digest("remote"), Name: "remote", Provider: "codex", Status: "idle"}, Body: &body, Files: []string{fid}}
	text, err := EncodePacket(me.UserID, packet)
	if err != nil {
		t.Fatal(err)
	}
	event := messageEvent{Type: "message", Channel: "C1", BotID: sender.BotID, User: sender.UserID, TS: "1700000000.123456", Thread: parent, Text: text}
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("Ev%d", 63+i)
		payload, e := json.Marshal(callback{"event_callback", id, "T1", event})
		if e != nil {
			t.Fatal(e)
		}
		if e = a.Stage(t.Context(), Envelope{Type: "events_api", ID: id, Payload: payload}); e != nil {
			t.Fatal(e)
		}
		a.drainEvents(t.Context(), time.Now())
	}
	acks := packetsIn(t, server, sender.UserID, parent, "ack", packet.ID)
	if len(acks) != 2 || acks[0].Result != "refused" || acks[1].FileError != "invalid_file_owner_or_type" || acks[0].FileError != acks[1].FileError || store.PendingCount(to.Session) != 0 {
		t.Fatalf("unexpected refusal: %+v", acks)
	}
}

// Once a share may have happened, nothing but the share itself may call it a failure: saying
// "not sent" would make the sender post the files again.
func TestUncertainShareIsNeverReportedAsFailed(t *testing.T) {
	l := configured(t)
	server := slacktest.New(t)
	me, bot := server.AddApp(), server.AddApp()
	online := NewClient(server.URL+"/api", me.AppToken, me.BotToken, slacktest.FileTransport(server.URL, server.Client().Transport))
	p := Peer{Channel: "C1", Name: "review-bot", BotID: bot.BotID, UserID: bot.UserID}
	key, _ := PeerKey("T1", me.BotID, p.Channel, bot.BotID, bot.UserID)
	a := adapter{worker: &worker{layout: l}, identity: Identity{TeamID: "T1", UserID: me.UserID, BotID: me.BotID}, client: online, online: store.Online, book: &presence{peers: map[string]peerRoster{key: {peer: p, explicit: true}}}}
	sender, err := store.Upsert(store.Registration{ID: "operator", Provider: "claude", Status: "idle", PreferredName: "operator", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file.txt")
	if err = os.WriteFile(file, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := core.Send(core.SendRequest{From: core.LocalParty(sender), To: botEntry(key, p.Name).Party, Attachments: []string{file}, AttachmentSource: core.SourceExternal, Summary: "external file"})
	if err != nil {
		t.Fatal(err)
	}
	status := func() store.Receipt {
		t.Helper()
		r, _, err := store.ReadReceipt(r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	exhaust := func() { // an upload that has been failing for a long time
		for i := range 50 {
			a.retries.Failed(r.ID, time.Now().Add(time.Duration(i-100)*time.Minute))
		}
	}
	exhaust()
	server.LoseNextCompletion()
	a.drainOutbox(t.Context(), time.Now())
	if got := status(); got.Status != store.Pending || got.CompletingFilesAt == 0 {
		t.Fatalf("after an unanswered share: %+v", got)
	}
	exhaust()
	a.client = NewClient("https://slack.invalid/api", me.AppToken, me.BotToken, roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") }))
	a.drainOutbox(t.Context(), time.Now().Add(10*time.Second))
	if got := status(); got.Status != store.Pending || got.CompletingFilesAt == 0 {
		t.Fatalf("a failed check called an uncertain share a failure: %+v", got)
	}
	a.client = online
	a.drainOutbox(t.Context(), time.Now().Add(30*time.Second))
	if got := status(); got.Status != store.Posted {
		t.Fatalf("after recovery: %+v", got)
	}
	if n, c := server.FileCounts(); n != 1 || c != 1 {
		t.Fatalf("uploads %d, shares %d", n, c)
	}
}

// intercept answers calls to one Web API method itself and passes everything else on.
func intercept(next http.RoundTripper, method string, answer func(*http.Request) (*http.Response, error)) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/"+method) {
			return answer(r)
		}
		return next.RoundTrip(r)
	})
}

// sharing queues one file for a cross-ping peer; the adapter's calls to method get answer instead.
func sharing(t *testing.T, method string, answer func(*http.Request) (*http.Response, error)) (*adapter, *slacktest.Server, store.Receipt) {
	t.Helper()
	l := configured(t)
	server := slacktest.New(t)
	me, peer := server.AddApp(), server.AddApp()
	client := NewClient(server.URL+"/api", me.AppToken, me.BotToken, intercept(slacktest.FileTransport(server.URL, server.Client().Transport), method, answer))
	p := Peer{Channel: "C1", Name: "beta", BotID: peer.BotID, UserID: peer.UserID, Bridge: true}
	key, _ := PeerKey("T1", me.BotID, p.Channel, peer.BotID, peer.UserID)
	session := Advertisement{ID: strings.Repeat("b", 40), Name: "reviewer", Provider: "claude", Status: "idle", Attachments: true}
	a := &adapter{worker: &worker{layout: l}, identity: Identity{TeamID: "T1", UserID: me.UserID, BotID: me.BotID}, client: client, online: store.Online,
		book: &presence{peers: map[string]peerRoster{key: {peer: p, sessions: []Advertisement{session}, expires: time.Now().Add(time.Hour).UnixMilli()}}}}
	cwd := t.TempDir()
	sender, err := store.Upsert(store.Registration{ID: "operator", Provider: "claude", Status: "idle", PreferredName: "operator", Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := core.Send(core.SendRequest{From: core.LocalParty(sender), To: entryFor(key, "beta", session, 1).Party, Attachments: []string{"a.txt"}, Summary: "file"})
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := store.ReadReceipt(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, server, r
}

func throttled(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"1"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// However a message ends while its hand-over is being retried, files that are in the channel are
// never called undelivered or expired.
func TestEveryEndingKeepsSharedFilesUnconfirmed(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *adapter, store.Receipt){
		"switched off": func(t *testing.T, _ *adapter, _ store.Receipt) {
			if err := store.AbandonAll("cross-ping is off."); err != nil {
				t.Fatal(err)
			}
		},
		"a day old, peer unknown": func(t *testing.T, a *adapter, r store.Receipt) {
			a.book.peers = nil
			if _, _, err := core.UpdateReceipt(r.ID, func(r *core.Receipt) { r.CreatedAt -= (25 * time.Hour).Milliseconds() }); err != nil {
				t.Fatal(err)
			}
		},
		"peer left": func(_ *testing.T, a *adapter, r store.Receipt) {
			a.book.peers[r.To.PeerKey] = peerRoster{peer: a.book.peers[r.To.PeerKey].peer, expires: time.Now().Add(time.Hour).UnixMilli()}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, server, r := sharing(t, "chat.postMessage", throttled)
			a.drainOutbox(t.Context(), time.Now()) // shares and verifies
			a.drainOutbox(t.Context(), time.Now()) // the hand-over is throttled
			if got, _, err := store.ReadReceipt(r.ID); err != nil || got.Status != store.Pending || got.RetryAt == 0 {
				t.Fatalf("after the throttle: %+v %v", got, err)
			}
			end(t, a, r)
			a.drainOutbox(t.Context(), time.Now().Add(time.Minute))
			if got, _, err := store.ReadReceipt(r.ID); err != nil || got.Status != store.Unconfirmed {
				t.Fatalf("receipt %+v %v", got, err)
			}
			if _, shares := server.FileCounts(); shares != 1 {
				t.Fatalf("%d shares", shares)
			}
		})
	}
}

// "Undeliverable" tells people that it is safe to send the files again. It may be said only when
// the files cannot be in the channel.
func TestOnlyUnsharedFilesAreUndeliverable(t *testing.T) {
	refuse := func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error":"channel_not_found"}`)), Request: r}, nil
	}
	offline := func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") }
	for name, c := range map[string]struct {
		method string
		answer func(*http.Request) (*http.Response, error)
		lose   bool          // the share happens, but its answer is lost
		later  time.Duration // how long the share has been uncertain
		want   string
	}{
		"upload refused":                    {"files.getUploadURLExternal", refuse, false, 0, store.Undeliverable},
		"share refused":                     {"files.completeUploadExternal", refuse, false, 0, store.Undeliverable},
		"share throttled":                   {"files.completeUploadExternal", throttled, false, 0, store.Pending},
		"shared, hand-over refused":         {"chat.postMessage", refuse, false, 0, store.Unconfirmed},
		"shared, hand-over expired":         {"chat.postMessage", refuse, false, 25 * time.Hour, store.Unconfirmed},
		"share uncertain, check offline":    {"files.info", offline, true, 0, store.Pending},
		"share uncertain, check refused":    {"files.info", refuse, true, 0, store.Pending},
		"share uncertain for three minutes": {"files.info", offline, true, 181 * time.Second, store.Unconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			a, server, r := sharing(t, c.method, c.answer)
			if c.lose {
				server.LoseNextCompletion()
			}
			a.drainOutbox(t.Context(), time.Now())
			if c.method == "chat.postMessage" { // the share is verified first and handed over on the next pass
				if r, _, _ := store.ReadReceipt(r.ID); r.Status != store.Pending {
					t.Fatalf("after the share: %+v", r)
				}
				if c.later > 0 { // the hand-over itself ran out of time
					if _, _, err := core.UpdateReceipt(r.ID, func(r *core.Receipt) { r.CreatedAt -= c.later.Milliseconds() }); err != nil {
						t.Fatal(err)
					}
				}
				a.drainOutbox(t.Context(), time.Now())
			}
			if c.lose {
				if _, _, err := core.UpdateReceipt(r.ID, func(r *core.Receipt) { r.CompletingFilesAt -= c.later.Milliseconds() }); err != nil {
					t.Fatal(err)
				}
				for i := range 50 { // however long and often the check has failed
					a.retries.Failed(r.ID, time.Now().Add(time.Duration(i-50)*time.Minute))
				}
				a.retries.Wait(r.ID, time.Now().Add(-time.Second), 0)
				a.drainOutbox(t.Context(), time.Now())
			}
			got, _, err := store.ReadReceipt(r.ID)
			if err != nil || got.Status != c.want {
				t.Fatalf("receipt %+v %v, want %s", got, err, c.want)
			}
		})
	}
}

// A connection that breaks or stops says nothing about a file.
func TestInterruptedTransfersAreNotFailures(t *testing.T) {
	l := configured(t)
	a := adapter{worker: &worker{layout: l}}
	local, err := store.Upsert(store.Registration{ID: "operator", Provider: "claude", Status: "idle", PreferredName: "operator", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := PeerKey("T1", "B1", "C1", "B2", "U2")
	sent, err := core.Send(core.SendRequest{From: core.LocalParty(local), To: botEntry(key, "review-bot").Party, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{sent.ID, "event"} {
		for i := range 50 {
			a.retries.Failed(id, time.Now().Add(time.Duration(i-50)*time.Minute))
		}
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	failed := fileRetry{delay: time.Second}
	a.fileDelay(stopped, sent.ID, failed)
	if r, _, _ := store.ReadReceipt(sent.ID); r.Status != store.Pending || a.postpone(stopped, "event", failed) {
		t.Fatalf("an interrupted transfer ended the message: %+v", r)
	}
	a.fileDelay(t.Context(), sent.ID, failed)
	if r, _, _ := store.ReadReceipt(sent.ID); r.Status != store.Undeliverable || !a.postpone(t.Context(), "event", failed) {
		t.Fatalf("a transfer that really kept failing must end: %+v", r)
	}
}

// Every uploaded file starts the count of failures anew.
func TestProgressIsNotFailing(t *testing.T) {
	a, _, r := sharing(t, "files.completeUploadExternal", throttled)
	for i := range 50 {
		a.retries.Failed(r.ID, time.Now().Add(time.Duration(i-100)*time.Minute))
	}
	a.drainOutbox(t.Context(), time.Now())
	if a.retries.Failed(r.ID, time.Now()) {
		t.Fatal("gave up although a file was just uploaded")
	}
}
