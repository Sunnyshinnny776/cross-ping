package codexwake

import (
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Two envelopes can share one Codex wake. Only its own line was shown by the
// terminal; the other item keeps its independently determined presentation.
func TestMixedStorageWake(t *testing.T) {
	for _, firstStorage := range []bool{true, false} {
		name := "peer wake"
		if firstStorage {
			name = "storage wake"
		}
		t.Run(name, func(t *testing.T) {
			testenv.New(t)
			if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
				t.Fatal(err)
			}
			to, err := store.Upsert(store.Registration{ID: "receiver", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			if err := core.SendStorageNotice(t.Context(), to, 1<<30, 73); err != nil {
				t.Fatal(err)
			}
			storage := store.ListReceipts()[0]
			msg, err := core.Send(core.SendRequest{From: core.Party{Session: "a", Name: "sam", Provider: "claude"}, To: core.LocalParty(to), Body: "body", Summary: "topic"})
			if err != nil {
				t.Fatal(err)
			}
			first := msg
			if firstStorage {
				first = storage
			}
			wakeText := core.CodexWakeText(core.Message{From: first.From, To: first.To, Summary: first.Summary, StorageNotice: first.StorageNotice})
			_, shared, err := store.BeginCodexWake(to, time.Now().Add(time.Minute).UnixMilli(), first.ID, wakeText)
			if err != nil || shared {
				t.Fatal(shared, err)
			}
			c, batch, guidance, err := Claim(to.Session, wakeText)
			if err != nil {
				t.Fatalf("claim: %+v %v", batch, err)
			}
			if firstStorage {
				if len(batch) != 1 || batch[0].ID != msg.ID || !strings.Contains(guidance, "do not repeat these IDs: "+storage.ID) ||
					!strings.Contains(guidance, "Show one receive notice for each of these envelopes: "+msg.ID) {
					t.Fatal(guidance)
				}
			} else if len(batch) != 2 || !strings.Contains(guidance, "Show the storage notice line for each of these IDs: "+storage.ID) ||
				!strings.Contains(guidance, "(covered by Codex queue): "+msg.ID) {
				t.Fatal(guidance)
			}
			if err := c.Confirm(store.TransportPromptInject); err != nil {
				t.Fatal(err)
			}
			_, again, guidance, err := Claim(to.Session, wakeText)
			if err != nil || len(again) != 0 || !strings.Contains(guidance, "End this wake silently") {
				t.Fatal(again, guidance, err)
			}
		})
	}
}

// Confirming the claim must still settle a notice whose envelope was suppressed.
func TestStorageOnlyWakeIsSilent(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
		t.Fatal(err)
	}
	to, err := store.Upsert(store.Registration{ID: "receiver", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SendStorageNotice(t.Context(), to, 1<<30, 73); err != nil {
		t.Fatal(err)
	}
	r := store.ListReceipts()[0]
	text := core.StorageNoticeLabel + " · " + core.StorageNoticeText(1<<30, 73)
	_, _, err = store.BeginCodexWake(to, time.Now().Add(time.Minute).UnixMilli(), r.ID, text)
	if err != nil {
		t.Fatal(err)
	}
	c, messages, guidance, err := Claim(to.Session, text)
	if err != nil || c == nil || len(messages) != 0 || !strings.Contains(guidance, "End this storage wake silently") {
		t.Fatal(messages, guidance, err)
	}
	if err := c.Confirm(store.TransportPromptInject); err != nil {
		t.Fatal(err)
	}
	r, ok, err := store.ReadReceipt(r.ID)
	if err != nil || !ok || r.Status != store.Delivered || r.Transport.Kind != store.TransportPromptInject {
		t.Fatal(r, err)
	}
}
