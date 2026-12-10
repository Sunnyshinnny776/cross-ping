package slack

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// The production socket writes the envelope ACK only after Stage returns.
// Park the child at that boundary so the parent can verify the journal and
// kill the process without depending on socket timing.
type pauseAfterMessageStage struct{ *adapter }

func (a pauseAfterMessageStage) Stage(ctx context.Context, envelope Envelope) error {
	if err := a.adapter.Stage(ctx, envelope); err != nil {
		return err
	}
	var cb callback
	if err := json.Unmarshal(envelope.Payload, &cb); err != nil {
		return err
	}
	packet, err := DecodePacket(a.identity.UserID, cb.Event.Text)
	if err != nil || packet.Type != "message" {
		return nil
	}
	if err := store.WriteJSON(filepath.Join(a.state, "paused-envelope.json"), envelope); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestRestartAfterStageBeforeEnvelopeACK(t *testing.T) {
	t.Setenv("SLACKTEST_PAUSE_AFTER_STAGE", "beta")
	ctx, server, a, b := newTextDevices(t)
	to := waitDirectory(t, ctx, a, b.host, b.session.Name).Party
	waitDirectory(t, ctx, b, a.host, a.session.Name)
	// Keep the event journaled even if the routing goroutine reaches the peer ACK.
	release := server.HoldThreadReplies(b.app)
	defer release()
	r := sendThreadText(t, a, to, "before socket acknowledgement")
	var first Envelope
	if !testenv.Eventually(10*time.Second, func() bool {
		return readJSON(filepath.Join(b.state, "paused-envelope.json"), &first) == nil
	}) {
		t.Fatal("receiver did not reach the post-Stage boundary")
	}
	var cb callback
	if err := json.Unmarshal(first.Payload, &cb); err != nil || cb.ID == "" || first.ID == "" {
		t.Fatalf("invalid captured event: %v", err)
	}
	peer, err := PeerKey("T1", b.app.BotID, "C1", a.app.BotID, a.app.UserID)
	if err != nil {
		t.Fatal(err)
	}
	key, err := InboundID(peer, cb.ID)
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePacket(b.app.UserID, cb.Event.Text)
	if err != nil || p.Type != "message" || p.ID != r.ID {
		t.Fatalf("captured a different wire message: %v %v", p.ID, err)
	}
	journal := filepath.Join(b.state, "slack-events", key+".json")
	b.crash()
	var item stagedEvent
	if err := readJSON(journal, &item); err != nil || item.EventID != cb.ID || item.Event.Text != cb.Event.Text {
		t.Fatalf("durable event missing after kill: %v", err)
	}
	t.Setenv("SLACKTEST_PAUSE_AFTER_STAGE", "")
	b.restart()
	waitDirectory(t, ctx, b, a.host, a.session.Name)
	second := first.ID + "-redelivery"
	if err := server.Redeliver(ctx, b.app, second, first.Payload); err != nil {
		t.Fatal(err)
	}
	gotRetry := false
	for !gotRetry {
		select {
		case ack := <-server.Acks:
			if ack.BotID == b.app.BotID {
				if ack.EnvelopeID == first.ID {
					t.Fatal("crashed worker acknowledged the original envelope")
				}
				gotRetry = ack.EnvelopeID == second
			}
		case <-ctx.Done():
			t.Fatal("no socket ACK for redelivered event")
		}
	}
	release()
	m, parent := receiveThreadText(t, ctx, a, b, r, cb.Event.TS)
	if !testenv.Eventually(5*time.Second, func() bool {
		_, err := os.Stat(journal)
		return os.IsNotExist(err)
	}) {
		t.Fatal("redelivered event still pending after pickup")
	}
	selectStore(t, b.layout)
	again, msgs, err := store.ClaimInbox(b.session.Session)
	if again != nil {
		defer again.Abort()
	}
	if err != nil || len(msgs) != 0 {
		t.Fatalf("unexpected second delivery: %v %v", msgs, err)
	}
	t.Logf("event %s: original envelope %s unacknowledged; %s acknowledged; message %s accepted, inbound %s delivered once on %s", cb.ID, first.ID, second, r.ID, m.ID, parent)
}

func TestLostPeerACKSettlesWithoutRepost(t *testing.T) {
	ctx, server, a, b := newTextDevices(t)
	to := waitDirectory(t, ctx, a, b.host, b.session.Name).Party
	waitDirectory(t, ctx, b, a.host, a.session.Name)
	release := server.HoldThreadReplies(b.app)
	defer release()
	r := sendThreadText(t, a, to, "lose the business acknowledgement")
	posted := waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return r.PostedAt != 0 })
	if posted.Status != store.Pending || posted.Transport == nil || posted.Transport.Thread == "" || posted.AckBy != posted.PostedAt+180000 {
		t.Fatalf("unexpected publication: %+v", posted)
	}
	parent := posted.Transport.Thread
	text, err := EncodePacket(a.app.UserID, Packet{Type: "ack", ID: r.ID, Result: "accepted"})
	if err != nil {
		t.Fatal(err)
	}
	dropped := server.DropNextText(a.app, text)
	release()
	select {
	case <-dropped:
	case <-ctx.Done():
		t.Fatal("peer accepted ACK was not dropped")
	}
	selectStore(t, b.layout)
	claim, msgs, err := store.ClaimInbox(b.session.Session)
	if claim != nil {
		defer claim.Abort()
	}
	if err != nil || len(msgs) != 1 || msgs[0].Body != r.Summary || msgs[0].From.Thread != parent {
		t.Fatalf("peer inbox: %+v, %v", msgs, err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	waitReceipt(t, ctx, msgs[0].ID, func(r store.Receipt) bool { return r.Status == store.Delivered })

	// Bring only the persisted deadline forward. The running sender's ordinary
	// ClaimOutbox must perform the timeout transition and discard the item.
	selectStore(t, a.layout)
	short, applied, err := store.UpdateReceipt(r.ID, func(r *store.Receipt) { r.AckBy = time.Now().Add(500 * time.Millisecond).UnixMilli() })
	if err != nil || !applied || short.Status != store.Pending {
		t.Fatalf("before deadline: %+v %t %v", short, applied, err)
	}
	end := waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if end.Status != store.Unconfirmed || end.ReasonCode != store.ReasonNoAck || end.UpdatedAt < short.AckBy || end.PostedAt != posted.PostedAt {
		t.Fatalf("wrong timeout: %+v", end)
	}
	if !testenv.Eventually(5*time.Second, func() bool {
		for _, dir := range []string{"outbox", "outbox-claimed"} {
			if _, err := os.Stat(filepath.Join(a.state, dir, r.ID+".json")); !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}) {
		t.Fatal("settled outbox item still present")
	}
	if len(packetsIn(t, server, b.app.UserID, "", "message", r.ID)) != 1 || len(packetsIn(t, server, b.app.UserID, parent, "message", r.ID)) != 0 || len(packetsIn(t, server, a.app.UserID, parent, "ack", r.ID)) != 1 {
		t.Fatal("duplicate publication or missing recorded peer ACK")
	}
	t.Logf("wire %s parent %s: one post and one dropped accepted ACK; receiver delivered, sender %s/%s", r.ID, parent, end.Status, end.ReasonCode)
}
