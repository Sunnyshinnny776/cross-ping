package core

import (
	"os"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestChatGPTDeliveryBoundary(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	chat := Party{Provider: proc.ProviderChatGPT, Session: "chat"}
	peer := Party{Remote: true, PeerKey: "peer", RemoteID: "other"}
	for _, r := range []SendRequest{
		{From: chat, To: peer, Body: "text"},
		{From: peer, To: chat, Body: "text", ReceivedID: "s0000000000000000000000000000000000000000"},
		{From: Party{Session: "codex"}, To: chat, Body: "text", NotifyWhenIdle: true},
		{From: chat, To: Party{Session: "local"}, Body: "text", Attachments: []string{"item"}},
	} {
		if err := check(r); err == nil {
			t.Error("unexpected non-text or non-local delivery")
		}
	}
}

func TestChatGPTAndCodexText(t *testing.T) {
	_, _, codex := enabled(t)
	opts := store.DefaultOptions()
	opts.Wake = false
	if err := store.SetEnabled(true, opts); err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	born, _ := proc.StartTime(pid)
	g, err := store.OpenChatGPT(pid, born)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := g.Register("chat")
	if err != nil {
		t.Fatal(err)
	}
	prev := hostOf
	hostOf = func() (string, int, bool) { return proc.ProviderChatGPT, pid, true }
	t.Cleanup(func() { hostOf = prev })
	for _, id := range []*string{nil, &chat.Session} {
		if _, err := Identify(id); err == nil {
			t.Fatal("used generic identity for ChatGPT")
		}
	}
	for _, pair := range [][2]store.Session{{chat, codex}, {codex, chat}} {
		from, to := pair[0], pair[1]
		r, err := Send(SendRequest{From: LocalParty(from), To: LocalParty(to), Body: "local text"})
		if err != nil || r.Status != store.Pending || r.WakeRequested {
			t.Fatal("unexpected send", r, err)
		}
		c, items, err := store.ClaimInbox(to.Session)
		if err != nil || len(items) != 1 || items[0].From.Session != from.Session || items[0].Body != "local text" {
			t.Fatal("pickup failed", err)
		}
		if err := c.Confirm("check-inbox"); err != nil || receipt(t, r.ID).Status != store.Delivered {
			t.Fatal("confirmation failed", err)
		}
	}
}
