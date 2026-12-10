package feishu

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu/feishutest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// outboundFixture registers one local session and a Feishu recipient in an isolated store.
func outboundFixture(t *testing.T) (layout, store.Session, core.Party) {
	t.Helper()
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
		t.Fatal(err)
	}
	local, err := store.Upsert(store.Registration{ID: "sid-a", Provider: "codex", Status: "idle", PreferredName: "reviewer", Cwd: l.home})
	if err != nil {
		t.Fatal(err)
	}
	key := "feishu/" + feishutest.Tenant + "/cli_test1/" + feishutest.Chat + "/ou_1v2"
	adv := Advertisement{ID: strings.Repeat("b", 40), Name: "reviewer", Provider: "claude"}
	return l, local, remoteParty(key, "beta", adv)
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection reset after the request was sent")
}

func TestAmbiguousPostIsUnconfirmed(t *testing.T) {
	l, local, to := outboundFixture(t)
	r, err := core.Send(core.SendRequest{From: core.LocalParty(local), To: to, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient("https://feishu.invalid", "cli_test1", "s", failingTransport{})
	c.token, c.expires = "t", time.Now().Add(time.Hour) // the token is not the request under test
	a := &adapter{worker: &worker{layout: l}, config: config{AppID: "cli_test1", ChatID: feishutest.Chat, Peers: []Peer{{OpenID: "ou_1v2"}}}, client: c}
	if delay := a.postOutbox(t.Context(), r.ID, "", outgoing{"text", map[string]string{"text": "x"}}, false); delay != 0 {
		t.Fatalf("delay %v", delay)
	}
	got, _, _ := store.ReadReceipt(r.ID)
	if got.Status != store.Unconfirmed || got.ReasonCode != store.ReasonPostInterrupted || got.Reason != interruptedReason || got.Posting {
		t.Fatalf("receipt: %+v", got)
	}
}

func TestMissingPeerAckSettlesAsNoAck(t *testing.T) {
	l, local, to := outboundFixture(t)
	r, err := core.Send(core.SendRequest{From: core.LocalParty(local), To: to, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	posted := time.Now().Add(-ackWindow)
	if _, _, err = core.UpdateReceipt(r.ID, func(r *core.Receipt) {
		r.Transport = &store.Transport{Kind: transportBridge, Thread: "om_9"}
		r.PostedAt, r.AckBy = posted.UnixMilli(), posted.Add(ackWindow).UnixMilli()
	}); err != nil {
		t.Fatal(err)
	}
	a := &adapter{worker: &worker{layout: l}}
	a.settleAcks(posted.Add(ackWindow - time.Millisecond))
	if got, _, _ := store.ReadReceipt(r.ID); got.Status != store.Pending {
		t.Fatalf("settled before the deadline: %+v", got)
	}
	a.settleAcks(posted.Add(ackWindow))
	if got, _, _ := store.ReadReceipt(r.ID); got.Status != store.Unconfirmed || got.ReasonCode != store.ReasonNoAck {
		t.Fatalf("at the deadline: %+v", got)
	}
}

// No renewal and no busy or idle; a change must last, so quick open and close stays quiet.
func TestRosterIsPostedOnlyForChanges(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	server := feishutest.New(t)
	app, peer := server.AddApp(), server.AddApp()
	sessions := []store.Session{{Session: "sid-a", Name: "reviewer", Provider: "codex", Status: "idle"}}
	a := &adapter{worker: &worker{layout: l}, client: testClient(server, app), settle: rosterSettle,
		config: config{AppID: app.ID, ChatID: feishutest.Chat, Host: "alpha", Peers: []Peer{{OpenID: feishutest.OpenID(app, peer)}}},
		online: func() ([]store.Session, error) { return sessions, nil },
		book:   &presence{connection: "6f1d2c3b-1111-4222-8333-944455556666", peers: map[string]peerRoster{}}}
	var last publication
	posts := func() int { return len(server.Texts("")) }
	start := time.Now()
	step := func(at time.Duration, want int) {
		t.Helper()
		a.publishOnce(t.Context(), &last, start.Add(at))
		if got := posts(); got != want {
			t.Fatalf("at %v: %d roster posts, want %d", at, got, want)
		}
	}
	step(0, 1)
	sessions[0].Status = "busy"
	step(time.Minute, 1)
	step(72*time.Hour, 1) // never renewed
	day := 72 * time.Hour
	sessions[0].Name = "renamed"
	step(day+time.Second, 1)
	step(day+rosterSettle, 1)
	step(day+time.Second+rosterSettle, 2)
	original := sessions
	sessions = append(slices.Clone(original), store.Session{Session: "sid-b", Name: "short-lived", Provider: "claude", Status: "idle"})
	step(day+time.Minute, 2)
	sessions = original // closed again before it settled
	step(day+time.Minute+5*time.Second, 2)
	step(day+time.Hour, 2)
	a.book.joins++ // a peer joined and needs this roster now
	step(day+time.Hour+time.Second, 3)
	if text := server.Texts("")[2]; !strings.HasPrefix(text, "alpha · 1 session\n@bot\nrenamed · codex\n"+wireVersion+" roster ") {
		t.Fatalf("roster text %q", text)
	}
}

// A file that has failed for half an hour ends with a reason on both sides.
func TestHopelessTransfersAreGivenUp(t *testing.T) {
	l, local, to := outboundFixture(t)
	server := feishutest.New(t)
	app, peer := server.AddApp(), server.AddApp()
	a := &adapter{worker: &worker{layout: l}, client: testClient(server, app), online: store.Online, book: &presence{connection: newUUID(), peers: map[string]peerRoster{}},
		config: config{AppID: app.ID, ChatID: feishutest.Chat, Host: "alpha", Peers: []Peer{{OpenID: feishutest.OpenID(app, peer), Host: "beta"}}}}
	tired := time.Now().Add(-time.Hour)

	sent, err := core.Send(core.SendRequest{From: core.LocalParty(local), To: to, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		a.retries.Failed(sent.ID, tired.Add(time.Duration(i)*time.Minute))
	}
	stopping, stop := context.WithCancel(t.Context())
	stop()
	if a.tryFilesLater(stopping, sent.ID); func() bool { r, _, _ := store.ReadReceipt(sent.ID); return r.Status != store.Pending }() {
		t.Fatal("a disconnect ended the batch")
	}
	if delay := a.tryFilesLater(t.Context(), sent.ID); delay != 0 {
		t.Fatalf("one batch delays the queue by %v", delay)
	}
	if r, _, _ := store.ReadReceipt(sent.ID); r.Status != store.Undeliverable || r.ReasonCode != store.ReasonFeishuError {
		t.Fatalf("sender receipt: %+v", r)
	}

	root, err := testClient(server, peer).Send(t.Context(), feishutest.Chat, "", outgoing{"text", map[string]string{"text": "root"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	key, err := PeerKey(feishutest.Tenant, app.ID, feishutest.Chat, feishutest.OpenID(app, peer))
	if err != nil {
		t.Fatal(err)
	}
	a.book.peers[key] = peerRoster{peer: Peer{Host: "beta"}}
	server.FailDownloads(1 << 20)
	now := time.Now()
	item := stagedEvent{EventID: "ev1", Peer: key, Day: now.Format(time.DateOnly), At: now.UnixMilli(), Message: inbound{ID: root.MessageID, Root: root.MessageID, Created: now.UnixMilli(),
		Packet: Packet{Type: "message-files", ID: "m1abc", To: digest(local.Session), From: &Advertisement{ID: strings.Repeat("b", 40), Name: "reviewer", Provider: "claude"}, Body: body(""),
			Files: []FileRef{{MessageID: root.MessageID, Name: "a.txt", Size: 1, SHA256: strings.Repeat("0", 64)}}}}}
	unreachable := a.client
	a.client = NewClient("https://feishu.invalid", app.ID, "s", failingTransport{})
	if done, delay := a.handleEvent(t.Context(), "event", item, now); done || delay != 0 || a.retries.Due("event", now) {
		t.Fatalf("first failure: done %v, delay %v", done, delay)
	}
	// Time spent disconnected is not failing: neither a cancelled attempt nor a second one counts.
	decided := func() bool {
		entries, _ := os.ReadDir(filepath.Join(l.state, "feishu-decisions"))
		return len(entries) > 0
	}
	a.retries.Done("event")
	a.retries.Failed("event", tired.Add(-time.Hour))
	if done, _ := a.handleEvent(t.Context(), "event", item, now); done || decided() {
		t.Fatal("gave up after two attempts")
	}
	exhaust := func(key string) {
		for i := range 50 {
			a.retries.Failed(key, tired.Add(time.Duration(i)*time.Minute))
		}
	}
	exhaust("event")
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if done, _ := a.handleEvent(stopped, "event", item, now); done || decided() {
		t.Fatal("a disconnect was taken for a failed transfer")
	}
	if done, _ := a.handleEvent(t.Context(), "event", item, now); done || !decided() {
		t.Fatal("must decide once, and wait until the answer can be posted")
	}
	a.client = unreachable
	if done, delay := a.handleEvent(t.Context(), "event", item, now); !done || delay != 0 {
		t.Fatalf("give up: done %v, delay %v", done, delay)
	}
	if acks := server.Texts(root.MessageID); len(acks) != 1 || acks[0] != "@bot cross-ping · m1abc · refused (file_transfer_failed)" {
		t.Fatalf("answer %q", acks)
	}
}
