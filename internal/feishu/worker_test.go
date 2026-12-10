package feishu

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu/feishutest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func testLayout(t *testing.T) layout {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	l := layout{home, filepath.Join(home, "state"), filepath.Join(home, "var", "feishu")}
	if err := l.prepare(); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSON(filepath.Join(home, "enabled.json"), struct{}{}); err != nil {
		t.Fatal(err)
	}
	return l
}

func selectStore(t *testing.T, l layout) {
	t.Helper()
	t.Setenv("CROSS_PING_HOME", l.home)
	t.Setenv("CROSS_PING_STATE_DIR", l.state)
}

// A real worker in a separate OS process; only the session registry and the
// Feishu endpoint are substituted. Trust exactly the local test server's certificate.
func TestFeishuWorker(t *testing.T) {
	args := os.Args
	if len(args) < 4 || args[len(args)-3] != "feishu-fixture" {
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
	c := NewClient(args[len(args)-2], cfg.AppID, cfg.AppSecret, tr)
	err = runWorker(t.Context(), l, func(ctx context.Context, w *worker) error {
		if err := recoverPosts(); err != nil {
			return err
		}
		a := newAdapter(w, cfg, c)
		a.rosterInterval, a.settle = 15*time.Millisecond, 30*time.Millisecond
		return a.serve(ctx, socketTiming{time.Second, 30 * time.Second, 2 * time.Second, 20 * time.Millisecond, 30 * time.Second, 20 * time.Millisecond, time.Second})
	})
	if err != nil {
		t.Fatal(err)
	}
}

type device struct {
	layout
	host     string
	app      feishutest.App
	session  store.Session
	restart  func() func()
	shutdown func()
}

func launchWorker(t *testing.T, l layout, url, cert string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFeishuWorker$", "--", "feishu-fixture", url, cert)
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
	t.Cleanup(shutdown)
	return shutdown
}

func newDevices(t *testing.T) (context.Context, *feishutest.Server, device, device) {
	t.Helper()
	testenv.New(t)
	server := feishutest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cert := filepath.Join(t.TempDir(), "fixture.der")
	if err := os.WriteFile(cert, server.Certificate().Raw, 0600); err != nil {
		t.Fatal(err)
	}
	apps := []feishutest.App{server.AddApp(), server.AddApp()}
	start := func(i int, host, provider string) device {
		t.Helper()
		l := testLayout(t)
		selectStore(t, l)
		if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
			t.Fatal(err)
		}
		local, err := store.Upsert(store.Registration{ID: "sid-" + host, Provider: provider, Status: "idle", PreferredName: "reviewer", Cwd: l.home})
		if err != nil {
			t.Fatal(err)
		}
		own, peer := apps[i], apps[1-i]
		cfg := config{AppID: own.ID, AppSecret: own.Secret, ChatID: feishutest.Chat, Host: host, Peers: []Peer{{OpenID: feishutest.OpenID(own, peer)}}}
		if err := store.WriteJSON(filepath.Join(l.home, "feishu.json"), cfg); err != nil {
			t.Fatal(err)
		}
		d := device{layout: l, host: host, app: own, session: local}
		d.restart = func() func() { return launchWorker(t, l, server.URL, cert) }
		d.shutdown = d.restart()
		return d
	}
	return ctx, server, start(0, "alpha", "codex"), start(1, "beta", "claude")
}

func waitDirectory(t *testing.T, ctx context.Context, d device, host, name string) DirectoryEntry {
	t.Helper()
	for {
		list, err := Directory(d.home, d.state)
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

// transfer sends body from src to target and checks the peer ACK, the inbound envelope
// and its reply address. It returns the received message.
func transfer(t *testing.T, ctx context.Context, src, dst device, target core.Party, body string) (core.Receipt, core.Message) {
	t.Helper()
	selectStore(t, src.layout)
	sent, err := core.Send(core.SendRequest{From: core.LocalParty(src.session), To: target, Body: body, Summary: "摘要 " + body})
	if err != nil || sent.Status != store.Pending {
		t.Fatalf("enqueue: %+v %v", sent, err)
	}
	r := waitReceipt(t, ctx, sent.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if r.Status != store.Accepted || r.Transport == nil || r.Transport.Kind != transportBridge || !feishuMsgID.MatchString(r.Transport.Thread) || r.AckBy != r.PostedAt+180000 {
		t.Fatalf("sender receipt: %+v", r)
	}
	selectStore(t, dst.layout)
	claim, items, err := store.ClaimInbox(dst.session.Session)
	if err != nil || len(items) != 1 {
		t.Fatalf("inbox: %+v %v", items, err)
	}
	m := items[0]
	want := src.host + "/" + src.session.Name + " [" + m.From.Ref + "]#" + r.Transport.Thread
	if m.Body != body || m.Summary != sent.Summary || m.From.RemoteID != digest(src.session.Session) || m.From.Provider != src.session.Provider ||
		core.Address(m.From) != want || !strings.Contains(core.FormatEnvelope(m), fmt.Sprintf("Reply: send_message(to=%q)", want)) {
		t.Fatalf("inbound message %+v, want address %s", m, want)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	return r, m
}

func TestTwoWorkersExchangeTextAndReplies(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	if !strings.HasPrefix(toB.PeerKey, "feishu/"+feishutest.Tenant+"/"+a.app.ID+"/"+feishutest.Chat+"/") || toB.AcceptsAttachments != attach.Supported || toB.Channel != store.ChannelFeishu {
		t.Fatalf("remote party: %+v", toB)
	}

	sent, got := transfer(t, ctx, a, b, toB, "hello from alpha")
	root := sent.Transport.Thread

	// B answers on the original message through the envelope's reply address.
	selectStore(t, b.layout)
	to, err := core.ResolveSendTarget(core.Address(got.From), core.LocalParty(b.session), nil, nil, ResolveThread)
	if err != nil || to.Thread != root || to.Channel != store.ChannelFeishu {
		t.Fatalf("resolve reply: %+v %v", to, err)
	}
	reply, back := transfer(t, ctx, b, a, to, "reply from beta")
	if reply.Transport.Thread != root || back.From.Thread != root {
		t.Fatalf("reply left the root: %+v", reply.Transport)
	}
	if n := len(server.Texts(root)); n != 3 { // ACK, reply, ACK
		t.Fatalf("posts under root: %d", n)
	}

	// Redelivery of every event B received gives no second inbox item and no new ACK.
	acks := len(server.Texts(root))
	answered := len(server.Answers())
	server.Redeliver(b.app)
	for len(server.Answers()) < answered+2 { // B received the message and A's ACK
		select {
		case <-ctx.Done():
			t.Fatal("redelivered events were not answered")
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(200 * time.Millisecond) // let the routing pass handle the staged copies
	selectStore(t, b.layout)
	if _, items, err := store.ClaimInbox(b.session.Session); err != nil || len(items) != 0 {
		t.Fatalf("redelivery reached the inbox: %+v %v", items, err)
	}
	if got := len(server.Texts(root)); got != acks {
		t.Fatalf("redelivery posted %d new messages", got-acks)
	}
}

func TestPeopleAndStrangersNeverRoute(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	waitDirectory(t, ctx, a, "beta", "reviewer")
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	before := len(server.Answers())
	server.PersonMentions("cross-ping · m1 · accepted", a.app, b.app)
	for !(len(server.Answers()) >= before+2) {
		select {
		case <-ctx.Done():
			t.Fatal("person's message was not answered")
		case <-time.After(10 * time.Millisecond):
		}
	}
	for _, d := range []device{a, b} {
		entries, err := os.ReadDir(filepath.Join(d.state, "feishu-events"))
		if err == nil && len(entries) != 0 {
			t.Fatalf("person's message was staged: %v", entries)
		}
	}
}

// waitFor polls until ready holds.
func waitFor(t *testing.T, ctx context.Context, what string, ready func() bool) {
	t.Helper()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out: %s", what)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func listed(t *testing.T, d device) []DirectoryEntry {
	t.Helper()
	entries, err := Directory(d.home, d.state)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestGroupMessagesAreReadable(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	body := "Both checks passed.\n\n  <at user_id=\"all\">everyone</at> see https://example.com/report"
	selectStore(t, a.layout)
	sent, err := core.Send(core.SendRequest{From: core.LocalParty(a.session), To: toB, Body: body, Summary: "Checks passed"})
	if err != nil {
		t.Fatal(err)
	}
	r := waitReceipt(t, ctx, sent.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if r.Status != store.Accepted {
		t.Fatalf("receipt: %+v", r)
	}
	var shown string
	for _, text := range server.Texts("") {
		if strings.Contains(text, " message "+sent.ID+" ") {
			shown = text
		}
	}
	people, metadata, _ := strings.Cut(shown, "\n"+wireVersion+" ")
	if people != "alpha/reviewer → beta/reviewer\n@bot\nChecks passed\n"+body || len(metadata) > 180 || strings.Contains(metadata, "\n") {
		t.Fatalf("group message:\n%s\nmetadata %d characters", shown, len(metadata))
	}
	if acks := server.Texts(r.Transport.Thread); len(acks) != 1 || acks[0] != "@bot cross-ping · "+sent.ID+" · accepted" {
		t.Fatalf("confirmation %q", acks)
	}
	selectStore(t, b.layout)
	_, items, err := store.ClaimInbox(b.session.Session)
	if err != nil || len(items) != 1 || items[0].Body != body || items[0].Summary != "Checks passed" {
		t.Fatalf("inbox: %+v %v", items, err)
	}
}

// Delivering changed words as the sender's would be worse than not delivering them.
func TestAlteredMessageIsRefusedNeverDelivered(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	server.AlterPosts("order 1234", "order 1235")
	selectStore(t, a.layout)
	sent, err := core.Send(core.SendRequest{From: core.LocalParty(a.session), To: toB, Body: "Please approve order 1234.", Summary: "approval"})
	if err != nil {
		t.Fatal(err)
	}
	r := waitReceipt(t, ctx, sent.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if r.Status != store.Undeliverable || r.ReasonCode != store.ReasonRemoteRefused || !strings.Contains(r.Reason, "content_mismatch") {
		t.Fatalf("sender receipt: %+v", r)
	}
	answered := len(server.Answers())
	server.Redeliver(b.app)
	waitFor(t, ctx, "redelivered event", func() bool { return len(server.Answers()) > answered })
	time.Sleep(700 * time.Millisecond) // one routing pass
	selectStore(t, b.layout)
	if _, items, err := store.ClaimInbox(b.session.Session); err != nil || len(items) != 0 {
		t.Fatalf("altered message reached the inbox: %+v %v", items, err)
	}
	if acks := server.Texts(r.Transport.Thread); len(acks) != 1 || !strings.HasSuffix(acks[0], " · refused (content_mismatch)") {
		t.Fatalf("confirmation %q", acks)
	}
	// The channel itself still works.
	transfer(t, ctx, a, b, toB, "a later, unaltered message")
}

func TestStoppingIsAnnouncedAndAReconnectKeepsTheDirectory(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	waitDirectory(t, ctx, a, "beta", "reviewer")
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	connects := server.Endpoints(a.app)
	server.Disconnect(a.app)
	waitFor(t, ctx, "A reconnected", func() bool { return server.Endpoints(a.app) > connects && len(listed(t, a)) == 1 })

	b.shutdown()
	waitFor(t, ctx, "A dropped B's sessions", func() bool { return len(listed(t, a)) == 0 })
	texts := server.Texts("")
	if last := texts[len(texts)-1]; !strings.HasPrefix(last, "beta · offline\n@bot\n") {
		t.Fatalf("last group message %q", last)
	}
	b.shutdown = b.restart()
	waitDirectory(t, ctx, a, "beta", "reviewer")
	waitDirectory(t, ctx, b, "alpha", "reviewer") // A answers a new peer without being asked twice
}
