package core

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestStorageNoticeText(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		size  string
	}{
		{0, "0 B"}, {1023, "1023 B"}, {1536, "1.5 KiB"}, {3 << 20, "3.0 MiB"},
		{5 << 28, "1.2 GiB"}, {2 << 40, "2.0 TiB"},
	} {
		if got := FormatStorageBytes(tc.bytes); got != tc.size {
			t.Errorf("FormatStorageBytes(%d) = %q, want %q", tc.bytes, got, tc.size)
		}
		s := StorageNoticeText(tc.bytes, 73)
		if !strings.Contains(s, tc.size) || !strings.Contains(s, "crossping status") {
			t.Fatalf("invalid notice: %q", s)
		}
		if _, err := NormalizeSummary(s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStorageNoticeInbox(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
		t.Fatal(err)
	}
	to, err := store.Upsert(store.Registration{ID: idB, Provider: "claude", Status: store.StatusBusy})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := SendStorageNotice(ctx, to, 1<<30, 73); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-canceled dispatch:", err)
	}
	if err := SendStorageNotice(t.Context(), to, -1, 73); err == nil {
		t.Fatal("negative usage accepted")
	}
	if err := SendStorageNotice(t.Context(), store.Session{Session: idC}, 1<<30, 73); err == nil {
		t.Fatal("offline recipient accepted")
	}
	if len(store.ListReceipts()) != 0 {
		t.Fatal("a failed precondition created a receipt")
	}
	if err := SendStorageNotice(t.Context(), to, 1<<30, 73); err != nil {
		t.Fatal(err)
	}
	claim, batch, err := store.ClaimInbox(to.Session)
	if err != nil || len(batch) != 1 {
		t.Fatalf("inbox: %v %v", batch, err)
	}
	m := batch[0]
	if !IsStorageNotice(m) || m.StorageNotice.UsedBytes != 1<<30 || m.To.Session != to.Session {
		t.Fatal(m)
	}
	r := receipt(t, m.ID)
	if r.Status != store.Pending || !r.NoWake || r.WakeRequested || r.StorageNotice == nil ||
		r.StorageNotice.UsedBytes != 1<<30 || r.StorageNotice.FileCount != 73 || r.Summary != StorageNoticeText(1<<30, 73) {
		t.Fatal(r)
	}
	line := "> **Cross Ping 存储提醒** · 本机私有附件占用 1.0 GiB（73 个文件），可用 crossping status 查看。"
	envelope := FormatEnvelope(m)
	if !strings.HasSuffix(envelope, "\n"+line) || strings.Contains(envelope, "Reply:") {
		t.Fatal(envelope)
	}
	if err := claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	r = receipt(t, m.ID)
	if r.Status != store.Delivered || r.Transport.Kind != store.TransportCheckInbox || store.PendingCount(to.Session) != 0 {
		t.Fatal(r)
	}
	if c, extra, err := store.ClaimOutbox(); c != nil || len(extra) > 0 || err != nil {
		t.Fatal("unexpected outbox", extra, err)
	}
}

func TestStorageNoticeRequiresLocalSystem(t *testing.T) {
	const size = int64(1 << 30)
	for _, m := range []Message{
		{From: Party{Session: idA}, To: Party{Session: idB}, Body: "[cross-ping local storage notice]", Summary: StorageNoticeText(size, 73)},
		{From: Party{System: true}, To: Party{Session: idB}, Summary: StorageNoticeText(size, 73)}, // legacy system notice
		{From: Party{Remote: true, System: true}, To: Party{Session: idB}, StorageNotice: &store.StorageNotice{UsedBytes: size}},
		{From: Party{System: true}, To: Party{Session: idB, Remote: true}, StorageNotice: &store.StorageNotice{UsedBytes: size}},
	} {
		if IsStorageNotice(m) || strings.HasPrefix(CodexWakeText(m), StorageNoticeLabel) || strings.HasPrefix(FormatEnvelope(m), "[cross-ping local storage notice]") {
			t.Fatal("promoted a non-storage message", m)
		}
	}
}

func storageCodexRecipient(t *testing.T, e *testenv.Env) store.Session {
	t.Helper()
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	b, err := store.Upsert(store.Registration{ID: idB, Provider: "codex", Home: e.CodexHome, Status: store.StatusIdle})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStorageNoticeMissingCodexQueuesOnce(t *testing.T) {
	e := testenv.New(t)
	b := storageCodexRecipient(t, e)
	previous := findCodex
	findCodex = func(store.Session) (string, error) { return "", os.ErrNotExist }
	t.Cleanup(func() { findCodex = previous })
	if err := SendStorageNotice(t.Context(), b, 1<<30, 73); err != nil {
		t.Fatal(err)
	}
	rs := store.ListReceipts()
	if len(rs) != 1 || rs[0].ReasonCode != store.ReasonCodexMissing || rs[0].Status != store.Pending || store.PendingCount(b.Session) != 1 {
		t.Fatal("missing Codex should leave one queued notice", rs)
	}
}

func TestStorageNoticeQueueAndCancellation(t *testing.T) {
	e := testenv.New(t)
	b := storageCodexRecipient(t, e)
	log := fakeCodex(t, queueFixture{Replies: []queueReply{{Delay: 25 * time.Second}}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- SendStorageNotice(ctx, b, 1<<30, 73) }()
	want := StorageNoticeLabel + " · " + StorageNoticeText(1<<30, 73)
	if !testenv.Eventually(5*time.Second, func() bool {
		data, _ := os.ReadFile(log)
		return strings.Contains(string(data), "arg:"+want+"\n")
	}) {
		t.Fatal("queue did not receive the one-line storage notice")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("the inbox copy was durable before cancellation:", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("queue did not stop on cancellation")
	}
	rows := store.ListReceipts()
	if len(rows) != 1 || rows[0].WakeRequested || rows[0].Status != store.Pending ||
		rows[0].ReasonCode != store.ReasonCodexQueueFailed || store.PendingCount(b.Session) != 1 {
		t.Fatal("canceled wake lost the pending inbox fallback", rows)
	}
	if !IsCodexWakePrompt(want) || IsCodexWakePrompt(want+"\nmore") {
		t.Fatal("incorrect wake form detection")
	}
}
