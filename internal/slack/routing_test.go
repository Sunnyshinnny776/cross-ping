package slack

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func TestBridgeRedeliveryAfterPickup(t *testing.T) {
	l := configured(t)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	local, err := store.Upsert(store.Registration{ID: "local", Provider: "claude", PreferredName: "recipient", Status: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	a := &adapter{worker: &worker{layout: l}, online: store.Online}
	from := Advertisement{ID: digest("remote-session"), Name: "reviewer", Provider: "codex", Status: "idle"}
	body := "old peer without a summary or notice name"
	p := Packet{Type: "message", ID: "mdup", From: &from, To: digest(local.Session), Body: &body}
	key := "T1/B1/C1/B2/U2"
	id, _ := InboundID(key, p.ID)
	peer := Peer{Name: "remote", Channel: "C1", BotID: "B2", UserID: "U2", Bridge: true}
	deliver := func(eventID, want string) {
		t.Helper()
		result, err := a.incomingResult(t.Context(), stagedEvent{Peer: key, EventID: eventID}, peer, p, id, "12.000001")
		if err != nil || result.Result != want {
			t.Fatalf("%s = %q %v, want %s", eventID, result, err, want)
		}
	}
	deliver("Ev1", "accepted")
	deliver("Ev2", "accepted")
	claim, msgs, err := store.ClaimInbox(local.Session)
	if err != nil || len(msgs) != 1 || msgs[0].ID != id || msgs[0].Summary != "" {
		t.Fatalf("duplicate intake: %v %v", msgs, err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	deliver("Ev3", "accepted")
	if n := store.PendingCount(local.Session); n != 0 {
		t.Fatalf("replayed picked-up message (%d)", n)
	}
	p.To = digest("different-target")
	deliver("Ev4", "refused")

	p.ID = "moffline"
	id, _ = InboundID(key, p.ID)
	deliver("Ev5", "offline")
	if _, err = store.Upsert(store.Registration{ID: "different-target", Provider: "claude", Status: "idle"}); err != nil {
		t.Fatal(err)
	}
	deliver("Ev6", "offline")
	if n := store.PendingCount("different-target"); n != 0 {
		t.Fatal("replayed a prior offline decision")
	}
}

func TestPeerAcknowledgementBindings(t *testing.T) {
	configured(t)
	a := &adapter{}
	const key = "T1/B1/C1/B2/U2"
	for _, tt := range []struct {
		name, peer, thread, result, want, reason string
		late                                     bool
	}{
		{"wrong peer", "T1/B1/C1/B3/U3", "1.000000", "accepted", store.Pending, "", false},
		{"wrong thread", key, "2.000000", "accepted", store.Pending, "", false},
		{"missing thread", key, "", "accepted", store.Pending, "", false},
		{"accepted", key, "1.000000", "accepted", store.Accepted, "", false},
		{"offline", key, "1.000000", "offline", store.Undeliverable, store.ReasonRemoteOffline, false},
		{"refused", key, "1.000000", "refused", store.Undeliverable, store.ReasonRemoteRefused, false},
		{"late", key, "1.000000", "accepted", store.Unconfirmed, store.ReasonNoAck, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			deadline := now.Add(time.Minute)
			if tt.late {
				deadline = now.Add(-time.Second)
			}
			r := store.Receipt{ID: store.NewMessageID(), Status: store.Pending, To: core.Party{Remote: true, PeerKey: key},
				Transport: &store.Transport{Kind: store.TransportSlackBridge, Thread: "1.000000"}, PostedAt: now.UnixMilli(), AckBy: deadline.UnixMilli()}
			if err := store.CreateReceipt(r); err != nil {
				t.Fatal(err)
			}
			if !a.applyAck(stagedEvent{Peer: tt.peer, Event: messageEvent{Thread: tt.thread}}, Packet{Type: "ack", ID: r.ID, Result: tt.result}) {
				t.Fatal("failed to handle ACK")
			}
			got, _, err := store.ReadReceipt(r.ID)
			if err != nil || got.Status != tt.want || got.ReasonCode != tt.reason {
				t.Fatalf("receipt: %+v %v", got, err)
			}
		})
	}
}

func TestOutboxAmbiguityAndRecovery(t *testing.T) {
	l := configured(t)
	var posts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	key := "T1/B1/C1/B2/U2"
	entry := Advertisement{ID: digest("target"), Name: "reviewer", Provider: "codex", Status: "busy"}
	a := &adapter{worker: &worker{layout: l}, client: NewClient(server.URL, "xapp-fixture", "xoxb-fixture", server.Client().Transport),
		book: &presence{peers: map[string]peerRoster{key: {peer: Peer{Channel: "C1", UserID: "U2", Bridge: true}, sessions: []Advertisement{entry}, expires: time.Now().Add(time.Minute).UnixMilli()}}}}
	to := entryFor(key, "other", entry, 0).Party
	for _, posting := range []bool{true, false} {
		from := core.Party{Session: "s1", Provider: "claude", Name: "author"}
		r, err := core.Send(core.SendRequest{From: from, To: to, Body: "payload", Summary: "summary"})
		if err != nil {
			t.Fatal(err)
		}
		if posting {
			if _, _, err = core.UpdateReceipt(r.ID, func(r *store.Receipt) { r.Posting = true }); err != nil {
				t.Fatal(err)
			}
			if err = recoverPosts(); err != nil {
				t.Fatal(err)
			}
		}
		a.drainOutbox(context.Background(), time.Now())
		a.drainOutbox(context.Background(), time.Now())
		got, _, err := store.ReadReceipt(r.ID)
		if err != nil || got.Status != store.Unconfirmed || got.ReasonCode != store.ReasonPostInterrupted {
			t.Fatalf("ambiguous: %+v %v", got, err)
		}
	}
	if posts.Load() != 1 {
		t.Fatalf("expected one post overall, got %d", posts.Load())
	}
}

func TestRefusedIntakeDoesNotRetryAfterRateWindow(t *testing.T) {
	l := configured(t)
	local, err := store.Upsert(store.Registration{ID: "target", Provider: "claude", Status: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	key := "T1/B1/C1/B2/U2"
	from := Advertisement{ID: digest("peer"), Name: "peer", Provider: "codex", Status: "busy", NoticeName: "snow"}
	peer := Peer{Channel: "C1", BotID: "B2", UserID: "U2", Name: "other", Bridge: true}
	body := "text"
	packet := Packet{Type: "message", ID: "mrefused", To: digest(local.Session), From: &from, Body: &body}
	id, _ := InboundID(key, packet.ID)
	remote := entryFor(key, peer.Name, from, 0).Party
	var seeds []string
	for range 20 {
		r := store.Receipt{ID: store.NewMessageID(), From: remote, To: core.LocalParty(local), CreatedAt: time.Now().UnixMilli(), Status: store.Delivered}
		if err = store.CreateReceipt(r); err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, r.ID)
	}
	a := &adapter{worker: &worker{layout: l}, online: store.Online}
	for attempt := 0; attempt < 2; attempt++ {
		result, e := a.incomingResult(t.Context(), stagedEvent{Peer: key}, peer, packet, id, "5.000001")
		if e != nil || result.Result != "refused" {
			t.Fatalf("rate refusal: %q %v", result, e)
		}
		if attempt == 0 {
			for _, seed := range seeds {
				r, ok, e := store.ReadReceipt(seed)
				if e != nil || !ok {
					t.Fatal(e)
				}
				r.CreatedAt = time.Now().Add(-time.Hour).UnixMilli()
				if e = store.CreateReceipt(r); e != nil {
					t.Fatal(e)
				}
			}
		}
	}
	if store.PendingCount(local.Session) != 0 {
		t.Fatal("retried a terminal refusal")
	}
}

func TestAckBeforePublicationCheckpoint(t *testing.T) {
	configured(t)
	const key = "T1/B1/C1/B2/U2"
	r := store.Receipt{ID: store.NewMessageID(), Status: store.Pending, Posting: true, To: core.Party{Remote: true, PeerKey: key}}
	if err := store.CreateReceipt(r); err != nil {
		t.Fatal(err)
	}
	a := adapter{}
	e := stagedEvent{Peer: key, Event: messageEvent{Thread: "1.000000"}}
	ack := Packet{Type: "ack", ID: r.ID, Result: "accepted"}
	if a.applyAck(e, ack) {
		t.Fatal("consumed early ACK without a posted thread")
	}
	_, _, err := core.UpdateReceipt(r.ID, func(r *core.Receipt) {
		r.Posting = false
		r.PostedAt = time.Now().UnixMilli()
		r.AckBy = r.PostedAt + 180000
		r.Transport = &store.Transport{Kind: store.TransportSlackBridge, Thread: e.Event.Thread}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !a.applyAck(e, ack) {
		t.Fatal("failed to replay matching ACK")
	}
	got, _, err := store.ReadReceipt(r.ID)
	if err != nil || got.Status != store.Accepted {
		t.Fatalf("late checkpoint: %+v %v", got, err)
	}
}

func TestTerminalReceiptVetoesPost(t *testing.T) {
	l := configured(t)
	a := adapter{worker: &worker{layout: l}} // any network attempt would hit a nil client
	id := store.NewMessageID()
	r := store.Receipt{ID: id, Status: store.Pending, CreatedAt: time.Now().UnixMilli()}
	if err := store.CreateReceipt(r); err != nil {
		t.Fatal(err)
	}
	// The sender has already passed its enable check. Disable wins the receipt lock.
	_, _, err := core.UpdateReceipt(id, func(r *core.Receipt) { r.Status = store.Undeliverable; r.ReasonCode = store.ReasonDisabled })
	if err != nil {
		t.Fatal(err)
	}
	a.postOutboxText(t.Context(), id, true, Post{Channel: "C1", Text: "must not publish"})
	got, _, err := store.ReadReceipt(id)
	if err != nil || got.Status != store.Undeliverable || got.Posting {
		t.Fatalf("terminal receipt overwritten: %+v %v", got, err)
	}
}
