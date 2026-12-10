package slack

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack/slacktest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func sendThreadText(t *testing.T, src textDevice, to core.Party, body string) core.Receipt {
	t.Helper()
	selectStore(t, src.layout)
	r, err := core.Send(core.SendRequest{From: core.LocalParty(src.session), To: to, Body: body, Summary: body})
	if err != nil || r.Status != store.Pending {
		t.Fatalf("enqueue thread text: %+v %v", r, err)
	}
	return r
}

func receiveThreadText(t *testing.T, ctx context.Context, src, dst textDevice, sent core.Receipt, parent string) (core.Message, string) {
	t.Helper()
	selectStore(t, src.layout)
	r := waitReceipt(t, ctx, sent.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if r.Status != store.Accepted || r.Transport == nil || r.Transport.Thread == "" {
		t.Fatalf("peer receipt: %+v", r)
	}
	if parent != "" && parent != r.Transport.Thread {
		t.Fatalf("reply moved to another thread: %s", r.Transport.Thread)
	}
	parent = r.Transport.Thread
	selectStore(t, dst.layout)
	claim, items, err := store.ClaimInbox(dst.session.Session)
	if err != nil || len(items) != 1 {
		t.Fatalf("thread inbox: %+v %v", items, err)
	}
	m := items[0]
	want := src.host + "/" + src.session.Name + " [" + m.From.Ref + "]#" + parent
	if m.From.RemoteID != digest(src.session.Session) || m.To.Session != dst.session.Session || m.Summary != sent.Summary || m.Body != sent.Summary ||
		core.Address(m.From) != want || !strings.Contains(core.FormatEnvelope(m), fmt.Sprintf("Reply: send_message(to=%q)", want)) {
		t.Fatalf("wrong thread envelope: %+v, want %s", m, want)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	inbound, ok, err := store.ReadReceipt(m.ID)
	if err != nil || !ok || inbound.Status != store.Delivered {
		t.Fatalf("inbound receipt %s after pickup: %s, %v", m.ID, inbound.Status, err)
	}
	return m, parent
}

func lookupTestReply(t *testing.T, d textDevice, address string) core.Party {
	t.Helper()
	selectStore(t, d.layout)
	to, err := core.ResolveSendTarget(address, core.LocalParty(d.session), nil, nil, ResolveThread)
	if err != nil {
		t.Fatalf("lookup %q: %v", address, err)
	}
	return to
}

func packetsIn(t *testing.T, server *slacktest.Server, user, parent, kind, id string) []Packet {
	t.Helper()
	var found []Packet
	for _, text := range server.ThreadTexts("C1", parent) {
		p, err := DecodePacket(user, text)
		if err == nil && p.Type == kind && p.ID == id {
			found = append(found, p)
		}
	}
	return found
}

func TestTwoWorkersThreadOwnership(t *testing.T) {
	ctx, server, a, b := newTextDevices(t)
	target := waitDirectory(t, ctx, a, b.host, b.session.Name).Party
	waitDirectory(t, ctx, b, a.host, a.session.Name)
	// Each transfer or roster change gets the same bounded wait. Earlier
	// transfers and the worker restart must not consume a later reply's time.
	step := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		t.Cleanup(cancel)
		return ctx
	}
	sent := sendThreadText(t, a, target, "open a conversation")
	root, parent := receiveThreadText(t, step(), a, b, sent, "")
	saved := core.Address(root.From)
	for _, d := range []*textDevice{&a, &b} {
		selectStore(t, d.layout)
		if _, err := store.Rename(d.session.Session, d.host+"-renamed"); err != nil {
			t.Fatal(err)
		}
		d.session, _ = store.Read(d.session.Session)
	}
	waitDirectory(t, step(), a, b.host, b.session.Name)
	waitDirectory(t, step(), b, a.host, a.session.Name)
	b.shutdown()
	// Resolve the original envelope even while B's directory is unavailable.
	to := lookupTestReply(t, b, saved)
	reply := sendThreadText(t, b, to, "reply from original session")
	b.shutdown = b.restart()
	got, _ := receiveThreadText(t, step(), b, a, reply, parent)
	wire := packetsIn(t, server, a.app.UserID, parent, "message", reply.ID)
	if len(wire) != 1 || len(packetsIn(t, server, a.app.UserID, "", "message", reply.ID)) != 0 {
		t.Fatal("reply did not use the original Slack parent")
	}
	selectStore(t, a.layout)
	before, err := lookupOwner(a.state, got.From.PeerKey, parent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	text, err := EncodePacket(a.app.UserID, wire[0])
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(server.URL+"/api", b.app.AppToken, b.app.BotToken, server.Client().Transport)
	if _, err = client.PostMessage(t.Context(), Post{Channel: "C1", ThreadTS: parent, Text: text}); err != nil {
		t.Fatal(err)
	}
	if !testenv.Eventually(4*time.Second, func() bool { return len(packetsIn(t, server, b.app.UserID, parent, "ack", reply.ID)) >= 2 }) {
		t.Fatal("no repeat peer ACK")
	}
	after, err := lookupOwner(a.state, got.From.PeerKey, parent, time.Now())
	if err != nil || after.Activity != before.Activity || store.PendingCount(a.session.Session) != 0 {
		t.Fatalf("replay refreshed ownership or redelivered: %v", err)
	}
	back := lookupTestReply(t, a, core.Address(got.From))
	again := sendThreadText(t, a, back, "reply to the reply")
	received, _ := receiveThreadText(t, step(), a, b, again, parent)
	if len(packetsIn(t, server, b.app.UserID, parent, "message", again.ID)) != 1 {
		t.Fatal("reply to reply used a child timestamp")
	}

	selectStore(t, a.layout)
	if err = store.EndSession(a.session.Session); err != nil {
		t.Fatal(err)
	}
	replacement, err := store.Upsert(store.Registration{ID: "new-alpha", Provider: a.session.Provider, PreferredName: a.session.Name, Status: "idle"})
	if err != nil || replacement.Name != a.session.Name {
		t.Fatalf("replacement: %+v %v", replacement, err)
	}
	if _, err = core.ResolveSendTarget(core.Address(got.From), core.LocalParty(replacement), nil, nil, ResolveThread); err == nil {
		t.Fatal("new sender inherited the thread")
	}
	// Even a forged queued Party cannot bypass the adapter's own publish check.
	newA := a
	newA.session = replacement
	newA.session.NoticeName = a.session.NoticeName // even an identical notice label grants no ownership
	forged := sendThreadText(t, newA, back, "wrong sender")
	bad := waitReceipt(t, step(), forged.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if bad.ReasonCode != store.ReasonThreadNotOwned || len(packetsIn(t, server, b.app.UserID, parent, "message", forged.ID)) != 0 {
		t.Fatalf("wrong sender posted: %+v", bad)
	}
	last := sendThreadText(t, b, lookupTestReply(t, b, core.Address(received.From)), "old owner has exited")
	offline := waitReceipt(t, step(), last.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if offline.Status != store.Undeliverable || offline.ReasonCode != store.ReasonRemoteOffline {
		t.Fatalf("old thread lost its offline result: %+v", offline)
	}
	// Send a wire reply that explicitly targets the new same-name session. Even
	// though that ID is live and this is the right peer and parent, it is not the owner.
	body := "incorrectly retargeted reply"
	forgedPacket := Packet{Type: "message", ID: store.NewMessageID(), To: digest(replacement.Session),
		From: &Advertisement{ID: digest(b.session.Session), Name: b.session.Name, Provider: b.session.Provider, NoticeName: b.session.NoticeName, Status: "idle"}, Body: &body}
	text, err = EncodePacket(a.app.UserID, forgedPacket)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.PostMessage(t.Context(), Post{Channel: "C1", ThreadTS: parent, Text: text}); err != nil {
		t.Fatal(err)
	}
	if !testenv.Eventually(4*time.Second, func() bool {
		acks := packetsIn(t, server, b.app.UserID, parent, "ack", forgedPacket.ID)
		return len(acks) == 1 && acks[0].Result == "offline"
	}) {
		t.Fatal("retargeted thread reply was not rejected by receiver")
	}
	selectStore(t, a.layout)
	if store.PendingCount(replacement.Session) != 0 {
		t.Fatal("replacement received an old thread")
	}
}
