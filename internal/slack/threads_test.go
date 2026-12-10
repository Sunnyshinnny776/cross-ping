package slack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func TestStoredThreadOwnerAndLifetime(t *testing.T) {
	l := configured(t)
	local, err := store.Upsert(store.Registration{ID: "original", Provider: "claude", Status: "idle", PreferredName: "local"})
	if err != nil {
		t.Fatal(err)
	}
	const key = "T1/B1/C1/B2/U2"
	const parent = "1700000000.000001"
	peer := entryFor(key, "other", Advertisement{ID: digest("other-session"), Name: "reviewer", Provider: "codex", Status: "idle"}, 0).Party
	peer.Thread = parent
	now := time.Now().Truncate(time.Millisecond)
	at := now.Add(-threadLifetime + time.Hour)
	if err = rememberThread(l.state, local.Session, peer, at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	old := baseAddress(peer)
	peer.Name = "renamed"
	if err = rememberThread(l.state, local.Session, peer, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{old, baseAddress(peer)} {
		got, e := ResolveThread(local.Session, base, parent)
		if e != nil || got.RemoteID != peer.RemoteID || got.PeerKey != key || got.Thread != parent {
			t.Fatalf("resolve %q: %+v %v", base, got, e)
		}
	}
	if b, e := lookupOwner(l.state, key, parent, now.Add(threadLifetime-time.Millisecond)); e != nil || b.Activity != now.UnixMilli() {
		t.Fatalf("active at last millisecond: %+v %v", b, e)
	}
	if _, e := lookupOwner(l.state, key, parent, now.Add(threadLifetime)); !errors.Is(e, errThreadNotOwned) {
		t.Fatalf("48h boundary: %v", e)
	}
	if _, e := lookupOwner(l.state, "T1/B1/C2/B2/U2", parent, now); !errors.Is(e, errThreadNotOwned) {
		t.Fatalf("foreign channel: %v", e)
	}
	if e := rememberThread(l.state, "replacement", peer, now.UnixMilli()); !errors.Is(e, errThreadNotOwned) {
		t.Fatalf("binding transferred: %v", e)
	}
	wrong := peer
	wrong.RemoteID = digest("other-session-2")
	wrong.Ref = digest(key + "/" + wrong.RemoteID)[:6]
	if e := rememberThread(l.state, local.Session, wrong, now.UnixMilli()); !errors.Is(e, errThreadNotOwned) {
		t.Fatalf("different peer session: %v", e)
	}
	if _, e := ResolveThread(local.Session, "invented ["+peer.Ref+"]", parent); !errors.Is(e, errThreadNotOwned) {
		t.Fatalf("invented full address: %v", e)
	}
	if _, e := ResolveThread(local.Session, old, "../x"); !errors.Is(e, errThreadNotOwned) {
		t.Fatalf("invalid timestamp: %v", e)
	}
	pruneThreads(l.state, now.Add(threadLifetime))
	if _, e := os.Stat(filepath.Join(l.state, "slack-threads", parent+".json")); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("expired file: %v", e)
	}
}

func TestThreadReceiptRecovery(t *testing.T) {
	l := configured(t)
	local, err := store.Upsert(store.Registration{ID: "owner", Provider: "claude", Status: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	p := botEntry("T1/B1/C1/B2/U2", "review-bot").Party
	p.Thread = "1720000000.123456"
	at := time.Now().Add(-30 * time.Minute).UnixMilli()
	r := core.Receipt{ID: "s" + digest("received"), From: p, To: core.LocalParty(local), CreatedAt: at, Status: store.Delivered, UpdatedAt: time.Now().UnixMilli()}
	if err = store.CreateReceipt(r); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveThread(local.Session, baseAddress(p), p.Thread)
	if err != nil || got != p {
		t.Fatalf("receipt-only interval: %+v %v", got, err)
	}
	if _, err = os.Stat(filepath.Join(l.state, "slack-threads")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reader wrote a binding")
	}
	if err = restoreThreads(l.state, time.Now()); err != nil {
		t.Fatal(err)
	}
	b, err := lookupOwner(l.state, p.PeerKey, p.Thread, time.Now())
	if err != nil || b.Activity != at {
		t.Fatalf("pickup extended lease: %+v %v", b, err)
	}
	if _, err = lookupOwner(l.state, p.PeerKey, p.Thread, time.UnixMilli(at).Add(threadLifetime)); !errors.Is(err, errThreadNotOwned) {
		t.Fatalf("recent pickup revived expired receipt: %v", err)
	}
}

func TestPlainBotReplyUsesOriginalSession(t *testing.T) {
	l := configured(t)
	local, err := store.Upsert(store.Registration{ID: "first", Provider: "claude", Status: "idle", PreferredName: "api"})
	if err != nil {
		t.Fatal(err)
	}
	a := &adapter{worker: &worker{layout: l}, identity: Identity{UserID: "U1"}, online: store.Online}
	p := Peer{Name: "bot", Channel: "C1", BotID: "B2", UserID: "U2"}
	item := stagedEvent{Peer: "T1/B1/C1/B2/U2", EventID: "Ev1", Event: messageEvent{TS: fmt.Sprintf("%d.000001", time.Now().Unix()), Text: "<@U1> to api root"}}
	if done, _ := a.receiveBot(t.Context(), "", item, p); !done {
		t.Fatal("root failed")
	}
	if _, err = store.Rename(local.Session, "renamed"); err != nil {
		t.Fatal(err)
	}
	item.EventID = "Ev2"
	item.Event.Thread = item.Event.TS
	item.Event.TS = fmt.Sprintf("%d.000002", time.Now().Unix())
	item.Event.Text = "<@U1> reply"
	if done, _ := a.receiveBot(t.Context(), "", item, p); !done {
		t.Fatal("reply failed")
	}
	claim, items, err := store.ClaimInbox(local.Session)
	if err != nil || len(items) != 2 || items[1].Body != "reply" || items[1].From.Thread != item.Event.Thread {
		t.Fatalf("bot thread inbox: %+v %v", items, err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	if err = store.EndSession(local.Session); err != nil {
		t.Fatal(err)
	}
	replacement, err := store.Upsert(store.Registration{ID: "second", Provider: "claude", Status: "idle", PreferredName: "renamed"})
	if err != nil {
		t.Fatal(err)
	}
	item.EventID = "Ev3"
	if done, _ := a.receiveBot(t.Context(), "", item, p); !done || store.PendingCount(replacement.Session) != 0 {
		t.Fatal("reused name inherited bot thread")
	}
}

func TestIncomingThreadRequiresEntireBoundPair(t *testing.T) {
	l := configured(t)
	owner, err := store.Upsert(store.Registration{ID: "owner", Provider: "claude", Status: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.Upsert(store.Registration{ID: "other", Provider: "claude", Status: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	const key = "T1/B1/C1/B2/U2"
	const parent = "1711111111.000001"
	ad := Advertisement{ID: digest("remote1"), Name: "api", Provider: "codex", Status: "idle", NoticeName: "snow"}
	p := entryFor(key, "remote", ad, 0).Party
	p.Thread = parent
	if err = rememberThread(l.state, owner.Session, p, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	a := adapter{worker: &worker{layout: l}, online: store.Online}
	for _, tc := range []struct{ name, peer, thread, fromID, toID string }{
		{"another channel", "T1/B1/C2/B2/U2", parent, ad.ID, owner.Session},
		{"another peer", "T1/B1/C1/B3/U3", parent, ad.ID, owner.Session},
		{"another parent", key, "1711111111.000002", ad.ID, owner.Session},
		{"another remote session", key, parent, digest("remote2"), owner.Session},
		{"another local session", key, parent, ad.ID, other.Session},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from := ad
			from.ID = tc.fromID
			body := "must not enter any inbox"
			packet := Packet{Type: "message", ID: store.NewMessageID(), From: &from, To: digest(tc.toID), Body: &body}
			id, err := InboundID(tc.peer, packet.ID)
			if err != nil {
				t.Fatal(err)
			}
			result, err := a.acceptMessage(t.Context(), stagedEvent{Peer: tc.peer, Event: messageEvent{Thread: tc.thread}}, Peer{Name: "remote", Bridge: true}, packet, id, tc.thread)
			if err != nil || result != "offline" || store.PendingCount(tc.toID) != 0 {
				t.Fatalf("bad ownership: %q %v", result, err)
			}
		})
	}
}
