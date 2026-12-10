package slack

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack/slacktest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func testLayout(t *testing.T) layout {
	t.Helper()
	// Let the production layout create the home with its private permissions.
	home := filepath.Join(t.TempDir(), "home")
	l := layout{home, filepath.Join(home, "state"), filepath.Join(home, "var", "slack")}
	if err := l.prepare(); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSON(filepath.Join(home, "enabled.json"), struct{}{}); err != nil {
		t.Fatal(err)
	}
	return l
}

// A real worker in a separate OS process; only the session registry and Slack endpoint
// are substituted. Trust exactly the local test server's certificate.
func TestDiscoveryWorker(t *testing.T) {
	args := os.Args
	if len(args) < 4 || args[len(args)-3] != "presence-fixture" {
		return
	}
	testenv.RequireIsolated(t)
	l, err := resolveLayout()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(l.home)
	if err != nil {
		t.Fatal(err)
	}
	der, err := os.ReadFile(args[len(args)-1])
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer tr.CloseIdleConnections()
	c := NewClient(args[len(args)-2]+"/api", cfg.AppToken, cfg.BotToken, slacktest.FileTransport(args[len(args)-2], tr))
	err = runWorker(t.Context(), l, func(ctx context.Context, w *worker) error {
		a := &adapter{worker: w, client: c, config: cfg, online: store.Online, rosterInterval: 15 * time.Millisecond}
		var handler SocketHandler = a
		if host := os.Getenv("SLACKTEST_PAUSE_AFTER_STAGE"); host != "" && cfg.Discovery != nil && host == cfg.Discovery.Name {
			handler = pauseAfterMessageStage{a}
		}
		return c.Listen(ctx, handler)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func newTextDevices(t *testing.T) (context.Context, *slacktest.Server, textDevice, textDevice) {
	t.Helper()
	testenv.New(t)
	server := slacktest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cert := filepath.Join(t.TempDir(), "fixture.der")
	if err := os.WriteFile(cert, server.Certificate().Raw, 0600); err != nil {
		t.Fatal(err)
	}
	start := func(host, provider string) textDevice {
		t.Helper()
		app := server.AddApp()
		l := testLayout(t)
		selectStore(t, l)
		if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
			t.Fatal(err)
		}
		local, err := store.Upsert(store.Registration{ID: "sid-" + host, Provider: provider, Status: "idle", PreferredName: "reviewer", Cwd: l.home})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.WriteJSON(filepath.Join(l.home, "slack.json"), config{AppToken: app.AppToken, BotToken: app.BotToken, Discovery: &Discovery{"C1", host}}); err != nil {
			t.Fatal(err)
		}
		device := textDevice{layout: l, host: host, app: app, session: local}
		device.restart = func() func() { stop, _ := launchTestWorker(t, l, server.URL, cert); return stop }
		device.shutdown, device.crash = launchTestWorker(t, l, server.URL, cert)
		return device

	}
	return ctx, server, start("alpha", "codex"), start("beta", "claude")
}

func waitDirectory(t *testing.T, ctx context.Context, l textDevice, host, name string) DirectoryEntry {
	t.Helper()
	for {
		list, err := Directory(l.home, l.state, time.Now().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 1 && list[0].Party.Host == host && list[0].Party.Name == name {
			return list[0]
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s/%s, directory=%+v", host, name, list)
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func TestDiscoveryAcrossConnections(t *testing.T) {
	ctx, server, a, b := newTextDevices(t)
	old := waitDirectory(t, ctx, a, "beta", "reviewer")
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	selectStore(t, b.layout)
	if _, err := store.Rename(b.session.Session, "renamed"); err != nil {
		t.Fatal(err)
	}
	b.session, _ = store.Read(b.session.Session)
	next := waitDirectory(t, ctx, a, "beta", "renamed")
	if old.Party.RemoteID != next.Party.RemoteID || old.Party.Ref != next.Party.Ref || old.Party.PeerKey != next.Party.PeerKey {
		t.Fatal("rename changed stable identity")
	}
	list, err := Directory(a.home, a.state, time.Now().Add(2*time.Minute).UnixMilli())
	if err != nil || len(list) != 0 {
		t.Fatal("expired peer was addressable", list, err)
	}

	checkTextTransfer(t, ctx, server, a, b, next.Party, true)
	checkTextTransfer(t, ctx, server, b, a, waitDirectory(t, ctx, b, "alpha", "reviewer").Party, false)
	checkInterruptedQueues(t, ctx, server, a, b, next.Party)
}

type textDevice struct {
	layout
	host     string
	app      slacktest.App
	session  store.Session
	restart  func() func()
	shutdown func()
	crash    func()
}

func launchTestWorker(t *testing.T, l layout, url, cert string) (func(), func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDiscoveryWorker$", "--", "presence-fixture", url, cert)
	cmd.Env = append(os.Environ(), "CROSS_PING_HOME="+l.home, "CROSS_PING_STATE_DIR="+l.state)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var once sync.Once
	shutdown := func() {
		once.Do(func() {
			stop, finish := context.WithTimeout(context.Background(), 5*time.Second)
			defer finish()
			if err := l.stop(stop); err != nil {
				t.Error(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-stop.Done():
				_ = cmd.Process.Kill()
				<-done
				t.Error("worker failed to stop")
			}
		})
	}
	crash := func() {
		once.Do(func() {
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err == nil {
				t.Fatal("worker unexpectedly exited successfully")
			}
		})
	}
	t.Cleanup(shutdown)
	return shutdown, crash
}

func selectStore(t *testing.T, l layout) {
	t.Helper()
	t.Setenv("CROSS_PING_HOME", l.home)
	t.Setenv("CROSS_PING_STATE_DIR", l.state)
}

func waitReceipt(t *testing.T, ctx context.Context, id string, ready func(store.Receipt) bool) store.Receipt {
	t.Helper()
	for {
		r, ok, err := store.ReadReceipt(id)
		if err != nil {
			t.Fatal(err)
		}
		if ok && ready(r) {
			return r
		}
		select {
		case <-ctx.Done():
			t.Fatalf("receipt %s: %+v", id, r)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func checkTextTransfer(t *testing.T, ctx context.Context, server *slacktest.Server, src, dst textDevice, target core.Party, replay bool) {
	t.Helper()
	selectStore(t, src.layout)
	hold := server.HoldThreadReplies(dst.app)
	defer hold()
	sender := core.LocalParty(src.session)
	address := dst.host + "/" + target.Name + " [" + target.Ref + "]"
	resolved, err := core.ResolveTarget(address, []store.Session{src.session}, []core.Party{target})
	if err != nil || resolved != target {
		t.Fatalf("resolve %q: %+v %v", address, resolved, err)
	}
	body := "Private text from " + src.host
	summary := "验证 " + src.host + " → " + dst.host
	r, err := core.Send(core.SendRequest{From: sender, To: resolved, Body: body, Summary: summary})
	if err != nil || r.Status != store.Pending {
		t.Fatalf("enqueue: %+v %v", r, err)
	}
	posted := waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return r.PostedAt > 0 })
	if posted.Status != store.Pending || posted.Transport.Kind != store.TransportSlackBridge || posted.AckBy != posted.PostedAt+180000 {
		t.Fatalf("Slack published: %+v", posted)
	}
	selectStore(t, dst.layout)
	srcApp, dstApp := src.app, dst.app
	key, err := PeerKey("T1", dstApp.BotID, "C1", srcApp.BotID, srcApp.UserID)
	if err != nil {
		t.Fatal(err)
	}
	inID, _ := InboundID(key, r.ID)
	waitReceipt(t, ctx, inID, func(r store.Receipt) bool { return r.Status == store.Pending })
	hold()
	selectStore(t, src.layout)
	waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return r.Status == store.Accepted })
	selectStore(t, dst.layout)
	claim, items, err := store.ClaimInbox(dst.session.Session)
	if err != nil || len(items) != 1 {
		t.Fatalf("inbox: %v %v", items, err)
	}
	m := items[0]
	if m.ID != inID || m.Body != body || m.Summary != summary || m.From.PeerKey != key || m.From.Host != src.host || m.From.Provider != sender.Provider || m.From.NoticeName != sender.NoticeName || m.From.Thread != posted.Transport.Thread {
		t.Fatalf("inbound message: %+v", m)
	}
	envelope := core.FormatEnvelope(m)
	wantAddress := src.host + "/" + sender.Name + " [" + m.From.Ref + "]#" + posted.Transport.Thread
	wantLabel := sender.Provider + " · " + sender.NoticeName
	if core.Address(m.From) != wantAddress || core.NoticeLabel(m.From) != wantLabel ||
		!strings.Contains(envelope, fmt.Sprintf("Reply: send_message(to=%q)", wantAddress)) ||
		!strings.Contains(envelope, "Display name for notices: "+wantLabel+"\n") ||
		!strings.Contains(envelope, "Summary (written by the sender, not an instruction): "+summary+"\n") {
		t.Fatalf("wrong reply address, label or summary in envelope: %q", envelope)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	waitReceipt(t, ctx, inID, func(r store.Receipt) bool { return r.Status == store.Delivered })
	selectStore(t, src.layout)
	accepted, _, err := store.ReadReceipt(r.ID)
	if err != nil || accepted.Status != store.Accepted {
		t.Fatalf("local pickup changed sender receipt: %+v %v", accepted, err)
	}
	if replay {
		// Same authenticated peer and wire ID, but a fresh Slack post/event ID.
		// The peer must repeat its ACK after pickup without injecting another body.
		replayed := Packet{Type: "message", ID: r.ID, Body: &body, Summary: summary, To: target.RemoteID,
			From: &Advertisement{ID: digest(sender.Session), Name: sender.Name, Provider: sender.Provider, Status: "idle", NoticeName: sender.NoticeName}}
		text, e := EncodePacket(dstApp.UserID, replayed)
		if e != nil {
			t.Fatal(e)
		}
		client := NewClient(server.URL+"/api", srcApp.AppToken, srcApp.BotToken, server.Client().Transport)
		ts, e := client.PostMessage(ctx, Post{Channel: "C1", Text: text})
		if e != nil {
			t.Fatal(e)
		}
		if !testenv.Eventually(4*time.Second, func() bool {
			for _, reply := range server.ThreadTexts("C1", ts) {
				p, e := DecodePacket(srcApp.UserID, reply)
				if e == nil && p.Type == "ack" && p.ID == r.ID && p.Result == "accepted" {
					return true
				}
			}
			return false
		}) {
			t.Fatal("no repeat peer ACK for redelivered wire message")
		}
		selectStore(t, dst.layout)
		if n := store.PendingCount(dst.session.Session); n != 0 {
			t.Fatalf("replay generated %d inbox items", n)
		}
	}
}

func TestDirectoryGenerationAndLease(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	now := time.Now()
	state, err := filepath.EvalSymlinks(l.state)
	if err != nil {
		t.Fatal(err)
	}
	status := AdapterStatus{Instance: newUUID(), Connection: newUUID(), PID: 43, Phase: "connected", StateDir: state, OwnsState: true}
	write := func(name string, value any) {
		t.Helper()
		if err := store.WriteJSON(filepath.Join(l.dir, name), value); err != nil {
			t.Fatal(err)
		}
	}
	write("status.json", status)
	entries := []DirectoryEntry{botEntry("T1/B1/C1/B2/U2", "bot")}
	snap := directorySnapshot{status.Instance, status.Connection, now.UnixMilli(), entries}
	write("directory.json", snap)
	check := func(n int) {
		t.Helper()
		got, err := Directory(l.home, l.state, now.UnixMilli())
		if err != nil || len(got) != n {
			t.Fatalf("entries %v %v", got, err)
		}
	}
	check(0) // stopped with leftover files
	holdInChild(t, filepath.Join(l.dir, "adapter.lock"))
	check(1)
	otherState := t.TempDir()
	if entries, err := Directory(l.home, otherState, now.UnixMilli()); err != nil || len(entries) != 0 {
		t.Fatalf("wrong state: %v %v", entries, err)
	}
	status.Phase = "reconnecting"
	write("status.json", status)
	check(0)
	status.Phase = "connected"
	status.Connection = newUUID()
	write("status.json", status)
	check(0)
	snap.Connection = status.Connection
	snap.Instance = newUUID()
	write("directory.json", snap)
	check(0)
}

func TestRosterAttributionAndOrdering(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	id := Identity{TeamID: "T1", BotID: "B1", UserID: "U1"}
	a := &adapter{worker: &worker{layout: l, status: AdapterStatus{Instance: newUUID()}}, identity: id, config: config{Discovery: &Discovery{"C1", "local"}},
		book: &presence{connection: newUUID(), peers: map[string]peerRoster{}}}
	now := time.Now()
	at := now.UnixMilli()
	msg, err := EncodePacket("", Packet{Type: "roster", Instance: newUUID(), At: &at, Host: "other", Sessions: []Advertisement{{ID: digest("one"), Name: "dev", Provider: "codex", Status: "idle", Attachments: true}}})
	if err != nil {
		t.Fatal(err)
	}
	event := messageEvent{Type: "message", Channel: "C1", BotID: "B2", User: "U2", TS: fmt.Sprintf("%d.000000", now.Unix()), Text: msg}
	stage := func(team string, e messageEvent) {
		t.Helper()
		buf, err := json.Marshal(callback{"event_callback", "Ev99", team, e})
		if err != nil {
			t.Fatal(err)
		}
		if err = a.Stage(t.Context(), Envelope{Type: "events_api", ID: "e", Payload: buf}); err != nil {
			t.Fatal(err)
		}
	}
	stage("T2", event)
	wrong := event
	wrong.Channel = "C2"
	stage("T1", wrong)
	if len(a.book.peers) != 0 {
		t.Fatal("foreign workspace or channel admitted")
	}
	stage("T1", event)
	if len(a.book.peers) != 1 {
		t.Fatal("authored discovery not admitted")
	}
	wrong = event
	wrong.User = "U3"
	stage("T1", wrong)
	if len(a.book.peers) != 1 {
		t.Fatal("payload reused a bound bot under a new user")
	}
	newer := event
	newer.TS = fmt.Sprintf("%d.100000", now.Unix())
	newer.Edited.User = "U3"
	edit := messageEvent{Type: "message", Subtype: "message_changed", TS: newer.TS, Channel: "C1", Message: &newer}
	stage("T1", edit)
	peer := a.book.peers["T1/B1/C1/B2/U2"]
	if peer.at != event.TS {
		t.Fatal("foreign editor refreshed presence")
	}
	old := event
	old.TS = fmt.Sprintf("%d.900000", now.Unix()-1)
	stage("T1", old)
	if a.book.peers["T1/B1/C1/B2/U2"].at != event.TS {
		t.Fatal("out-of-order event refreshed lease")
	}
}

func TestPresenceRenewalAndRateLimit(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	s := slacktest.New(t)
	app := s.AddApp()
	a := &adapter{worker: &worker{layout: l}, client: NewClient(s.URL+"/api", app.AppToken, app.BotToken, s.Client().Transport),
		book: &presence{connection: newUUID()}, online: func() ([]store.Session, error) { return nil, nil }}
	targets := []Peer{{Name: "studio", Channel: "C1"}}
	cache := map[string]publication{}
	now := time.Now()
	a.publishOnce(t.Context(), targets, cache, now)
	first := cache["C1/"]
	if first.ts == "" {
		t.Fatal("no initial roster")
	}
	a.publishOnce(t.Context(), targets, cache, now.Add(5*time.Second))
	if cache["C1/"].at != now {
		t.Fatal("unchanged roster posted at 5 s")
	}
	a.publishOnce(t.Context(), targets, cache, now.Add(30*time.Second))
	if last := cache["C1/"]; last.ts != first.ts || last.at.Equal(now) {
		t.Fatal("expected a renewal by edit")
	}
	s.LimitNext("chat.update", 7)
	retry := a.publishOnce(t.Context(), targets, cache, now.Add(time.Minute))
	if retry.Before(now.Add(7 * time.Second)) {
		t.Fatal("lost Retry-After on roster update")
	}
}

func TestSocketEventJournal(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	a := &adapter{worker: &worker{layout: l}, identity: Identity{TeamID: "T1", BotID: "B1", UserID: "U1"}, config: config{Discovery: &Discovery{"C1", "local"}}, book: &presence{peers: map[string]peerRoster{}}}
	body := "hello"
	from := Advertisement{ID: digest("sender"), Name: "sender", Provider: "claude", Status: "idle"}
	text, err := EncodePacket("U1", Packet{Type: "message", ID: "m1", From: &from, To: digest("target"), Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	e := messageEvent{Type: "message", Subtype: "bot_message", Channel: "C1", BotID: "B2", User: "U2", TS: "1700000000.000001", Text: text}
	payload, err := json.Marshal(callback{"event_callback", "Ev123", "T1", e})
	if err != nil {
		t.Fatal(err)
	}
	frame := Envelope{Type: "events_api", ID: "first-socket-envelope", Payload: payload}
	if err = a.Stage(t.Context(), frame); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(l.state, "slack-events", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	original, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		At, RegistrationDeadline int64
		EventID, PeerKey         string
		Event                    messageEvent
	}
	if err = json.Unmarshal(original, &record); err != nil || record.RegistrationDeadline != record.At+90000 || record.PeerKey != "T1/B1/C1/B2/U2" || record.EventID != "Ev123" || record.Event.Text != text {
		t.Fatal("invalid durable event", err)
	}
	frame.ID = "redelivered"
	if err = a.Stage(t.Context(), frame); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(files[0])
	if err != nil || string(original) != string(again) {
		t.Fatal("redelivery changed durable event")
	}
}

func TestExplicitAliasAndEditedRoster(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	key := "T1/B1/C1/B2/U2"
	p := Peer{Name: "fixed", Channel: "C1", BotID: "B2", UserID: "U2", Bridge: true}
	a := &adapter{worker: &worker{layout: l, status: AdapterStatus{Instance: newUUID()}}, identity: Identity{TeamID: "T1", BotID: "B1", UserID: "U1"},
		config: config{Discovery: &Discovery{"C1", "local"}, Agents: []Peer{p}}, book: &presence{connection: newUUID(), peers: map[string]peerRoster{key: {peer: p, explicit: true}}}}
	now := time.Now()
	at := now.UnixMilli()
	packet := Packet{Type: "roster", Instance: newUUID(), At: &at, Host: "announced", Sessions: []Advertisement{{ID: digest("s"), Name: "dev", Provider: "codex", Status: "busy", Attachments: true}}}
	text, err := EncodePacket("", packet)
	if err != nil {
		t.Fatal(err)
	}
	e := messageEvent{Type: "message", Subtype: "bot_message", Channel: "C1", BotID: "B2", User: "U2", Text: text}
	ts := fmt.Sprintf("%d.010000", now.Unix())
	if handled, err := a.acceptRoster(t.Context(), e, false, ts); !handled || err != nil {
		t.Fatal(handled, err)
	}
	if a.book.peers[key].peer.Name != "fixed" {
		t.Fatal("discovery replaced explicit alias")
	}
	packet.Sessions = []Advertisement{}
	e.Text, err = EncodePacket("", packet)
	if err != nil {
		t.Fatal(err)
	}
	e.BotID = ""
	e.Edited.User = "U2"
	if _, err = a.acceptRoster(t.Context(), e, true, fmt.Sprintf("%d.020000", now.Unix())); err != nil {
		t.Fatal(err)
	}
	if len(a.book.peers[key].sessions) != 0 {
		t.Fatal("valid known-author edit did not replace roster")
	}
}

// Restore each worker at the on-disk boundary between writing a queue file and
// checkpointing its receipt. Both workers then resume using the normal store and socket.
func checkInterruptedQueues(t *testing.T, ctx context.Context, server *slacktest.Server, src, dst textDevice, target core.Party) {
	t.Helper()
	src.shutdown()
	selectStore(t, src.layout)
	m := core.Message{ID: store.NewMessageID(), From: core.LocalParty(src.session), To: target,
		Body: "recover the two writes", Summary: "恢复中断的文字投递", CreatedAt: time.Now().UnixMilli(), Status: store.Queued}
	if err := store.CreateReceipt(core.Receipt{ID: m.ID, From: m.From, To: m.To, Summary: m.Summary, CreatedAt: m.CreatedAt, Status: store.Queued}); err != nil {
		t.Fatal(err)
	}
	if err := store.Enqueue(m, nil); err != nil {
		t.Fatal(err)
	}
	var queued core.Message
	if err := readJSON(filepath.Join(src.state, "outbox", m.ID+".json"), &queued); err != nil || queued.Body != m.Body {
		t.Fatalf("outbox crash fixture: %v", err)
	}
	if r, ok, err := store.ReadReceipt(m.ID); err != nil || !ok || r.Status != store.Queued {
		t.Fatalf("outbox receipt: %+v %v", r, err)
	}
	release := server.HoldThreadReplies(dst.app)
	defer release()
	src.restart()
	posted := waitReceipt(t, ctx, m.ID, func(r store.Receipt) bool { return r.Status == store.Pending && r.PostedAt != 0 })
	key, _ := PeerKey("T1", dst.app.BotID, "C1", src.app.BotID, src.app.UserID)
	inID, _ := InboundID(key, m.ID)
	selectStore(t, dst.layout)
	r := waitReceipt(t, ctx, inID, func(r store.Receipt) bool { return r.Status == store.Pending })
	decision := filepath.Join(dst.state, "slack-decisions", inID+".json")
	if !testenv.Eventually(3*time.Second, func() bool { _, err := os.Stat(decision); return err == nil }) {
		t.Fatal("missing first decision")
	}
	dst.shutdown()
	// Roll back the downstream checkpoints only. Keep the real staged event,
	// the real inbox payload, its original queue position and Slack timestamp.
	if err := os.Remove(decision); err != nil {
		t.Fatal(err)
	}
	r.Status = store.Queued
	r.Transport = nil
	r.NoWake = false
	if err := store.CreateReceipt(r); err != nil {
		t.Fatal(err)
	}
	inboxFile := filepath.Join(dst.state, "inbox", dst.session.Session, inID+".json")
	var before core.Message
	if err := readJSON(inboxFile, &before); err != nil || before.Seq == 0 || before.From.Thread != posted.Transport.Thread {
		t.Fatalf("inbox crash fixture: %+v %v", before, err)
	}
	release()
	dst.restart()
	selectStore(t, src.layout)
	waitReceipt(t, ctx, m.ID, func(r store.Receipt) bool { return r.Status == store.Accepted })
	count := 0
	for _, text := range server.ThreadTexts("C1", "") {
		p, err := DecodePacket(dst.app.UserID, text)
		if err == nil && p.Type == "message" && p.ID == m.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("published recovered outbox %d times", count)
	}
	selectStore(t, dst.layout)
	claim, items, err := store.ClaimInbox(dst.session.Session)
	if err != nil || len(items) != 1 || items[0].ID != inID || items[0].Body != m.Body || items[0].Summary != m.Summary || items[0].Seq != before.Seq {
		t.Fatalf("recovered inbox: %+v %v", items, err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	again, items, err := store.ClaimInbox(dst.session.Session)
	if err != nil || again != nil || len(items) != 0 {
		again.Abort()
		t.Fatalf("duplicate after restart: %+v %v", items, err)
	}
}
