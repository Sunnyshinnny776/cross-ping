//go:build darwin || linux

package core

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// startedHost starts a codex host link and returns its PID once its arguments are readable.
func startedHost(t *testing.T, e *testenv.Env) int {
	t.Helper()
	pid := testenv.StartHost(t, e, proc.ProviderCodex).Process.Pid
	if !testenv.Eventually(time.Second, func() bool {
		argv, ok := proc.Arguments(pid)
		return ok && proc.MatchesProvider(proc.ProviderCodex, argv)
	}) {
		t.Fatal("the host never became readable")
	}
	return pid
}

// With the real snapshotter: a remote send copies files from the sender's registered working
// directory into private snapshots that the outbox message carries and the receipt doesn't; a
// refused batch makes the receipt undeliverable with the snapshotter's message; the receipt cleanup
// prunes snapshots whose receipt is gone.
func TestSendAttachments(t *testing.T) {
	e, a, _ := enabled(t)
	remote := Party{Remote: true, Host: "host", Name: "peer", Ref: "dddddd", PeerKey: "T/B/C/RB/RU", RemoteID: strings.Repeat("d", 40), Provider: "codex", AcceptsAttachments: true}
	if err := os.WriteFile(filepath.Join(a.Cwd, "notes.txt"), []byte("NOTES"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("OUTSIDE"), 0o600)
	outbox := func(id string) (Message, bool) {
		var m Message
		return m, store.ReadJSON(filepath.Join(e.StateDir, "outbox", id+".json"), &m)
	}

	// A file in the working directory, by a relative path; the caller's cwd plays no part.
	r, err := Send(SendRequest{From: LocalParty(a), To: remote, Body: "see file", Summary: "a file", Attachments: []string{"notes.txt"}})
	if err != nil || r.Status != store.Pending || len(r.Attachments) != 0 || r.Summary != "a file" {
		t.Fatalf("Send = %+v, %v", r, err)
	}
	m, ok := outbox(r.ID)
	if !ok || len(m.Attachments) != 1 || !strings.HasPrefix(m.Attachments[0], filepath.Join(e.StateDir, "attachments", r.ID)+string(filepath.Separator)) {
		t.Fatalf("outbox message = %+v, %v", m, ok)
	}
	if data, err := os.ReadFile(m.Attachments[0]); err != nil || !bytes.Equal(data, []byte("NOTES")) {
		t.Errorf("snapshot = %q, %v", data, err)
	}

	// A file outside the working directory needs share_files; the receipt records the refusal.
	refused, err := Send(SendRequest{From: LocalParty(a), To: remote, Body: "x", Attachments: []string{outside}})
	if err == nil || refused.Status != store.Undeliverable || refused.ReasonCode != store.ReasonAttachmentRejected || refused.Reason != err.Error() {
		t.Fatalf("outside cwd = %+v, %v", refused, err)
	}
	if _, queued := outbox(refused.ID); queued {
		t.Error("a refused batch was queued")
	}
	// The external source takes it, with an empty body.
	shared, err := Send(SendRequest{From: LocalParty(a), To: remote, Attachments: []string{outside}, AttachmentSource: SourceExternal})
	if m, ok := outbox(shared.ID); err != nil || shared.Status != store.Pending || !ok || len(m.Attachments) != 1 {
		t.Fatalf("external = %+v, %v, %+v", shared, err, m)
	}
	// The sender must still be a registered online session: missing or offline gets no snapshot.
	host := testenv.StartHost(t, e, proc.ProviderCodex)
	gone, _ := store.Upsert(store.Registration{ID: idC, Provider: proc.ProviderCodex, HostPID: host.Process.Pid, Cwd: a.Cwd})
	host.Process.Kill()
	host.Wait()
	for _, from := range []Party{{Session: "never-registered", Name: "x", Ref: "000000", Provider: "codex"}, LocalParty(gone)} {
		r, err := Send(SendRequest{From: from, To: remote, Body: "x", Attachments: []string{outside}, AttachmentSource: SourceExternal})
		if err == nil || err.Error() != errSenderGone.Error() || r.Status != store.Undeliverable || r.ReasonCode != store.ReasonAttachmentRejected {
			t.Errorf("sender %s = %+v, %v", from.Session, r, err)
		}
		if _, queued := outbox(r.ID); queued {
			t.Errorf("sender %s: queued", from.Session)
		}
		if _, err := os.Stat(filepath.Join(e.StateDir, "attachments", r.ID)); !os.IsNotExist(err) {
			t.Errorf("sender %s: snapshot made", from.Session)
		}
	}
	// An online session without a working directory still shares an absolute path externally.
	noCwd, _ := store.Upsert(store.Registration{ID: "no-cwd-session", Provider: proc.ProviderCodex, HostPID: startedHost(t, e)})
	if r, err := Send(SendRequest{From: LocalParty(noCwd), To: remote, Body: "x", Attachments: []string{outside}, AttachmentSource: SourceExternal}); err != nil || r.Status != store.Pending {
		t.Errorf("external without cwd = %+v, %v", r, err)
	}
	// Only a local session sends files.
	if _, err := Send(SendRequest{From: Party{System: true}, To: remote, Body: "x", Attachments: []string{"notes.txt"}}); err == nil {
		t.Error("a system message sent files")
	}

	// Cleanup: a snapshot outlives its receipt by no more than the prune after 48 h.
	later := time.Now().Add(49 * time.Hour).UnixMilli()
	if err := PruneReceipts(later); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.StateDir, "attachments", r.ID)); err != nil {
		t.Errorf("a snapshot with a receipt was pruned: %v", err)
	}
	os.Remove(filepath.Join(e.StateDir, "sent", r.ID+".json"))
	if err := PruneReceipts(later); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.StateDir, "attachments", r.ID)); !os.IsNotExist(err) {
		t.Errorf("the snapshot outlived its receipt: %v", err)
	}
}

// A Feishu recipient refuses a file over 30,000,000 bytes and an empty file with
// attachment_rejected and their own text, before copying and without a snapshot; a file of exactly
// the limit is queued, and a Slack recipient still takes an empty file.
func TestFeishuFileLimits(t *testing.T) {
	e, a, _ := enabled(t)
	slack := Party{Remote: true, Host: "host", Name: "peer", Ref: "dddddd", PeerKey: "T/B/C/RB/RU", RemoteID: strings.Repeat("d", 40), Provider: "codex", AcceptsAttachments: true}
	feishu := slack
	feishu.Channel, feishu.PeerKey = store.ChannelFeishu, "feishu/t/a/c/o"
	file := func(name string, size int64) string {
		path := filepath.Join(a.Cwd, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
		return name
	}
	empty, limit, over := file("empty.txt", 0), file("limit.bin", FeishuMaxFileBytes), file("over.bin", FeishuMaxFileBytes+1)
	if err := os.WriteFile(filepath.Join(a.Cwd, "notes.txt"), []byte("NOTES"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		paths        []string
		reason, text string
	}{
		{[]string{over}, store.ReasonAttachmentRejected, "Feishu accepts files of at most 30 MB each."},
		{[]string{"notes.txt", empty}, store.ReasonAttachmentRejected, "Feishu doesn't accept empty files."},
	} {
		r, err := Send(SendRequest{From: LocalParty(a), To: feishu, Body: "x", Attachments: c.paths})
		if err == nil || err.Error() != c.text || r.Status != store.Undeliverable || r.ReasonCode != c.reason || r.Reason != c.text {
			t.Errorf("Feishu %v = %+v, %v", c.paths, r, err)
		}
		if _, err := os.Stat(filepath.Join(e.StateDir, "outbox-feishu", r.ID+".json")); !os.IsNotExist(err) {
			t.Errorf("a refused Feishu batch was queued: %v", err)
		}
		if _, err := os.Stat(filepath.Join(e.StateDir, "attachments", r.ID)); !os.IsNotExist(err) {
			t.Errorf("a refused Feishu batch left a snapshot: %v", err)
		}
	}
	if r, err := Send(SendRequest{From: LocalParty(a), To: feishu, Body: "x", Attachments: []string{limit}}); err != nil || r.Status != store.Pending {
		t.Errorf("Feishu file at the limit = %+v, %v", r, err)
	}
	if r, err := Send(SendRequest{From: LocalParty(a), To: slack, Body: "x", Attachments: []string{empty}}); err != nil || r.Status != store.Pending {
		t.Errorf("Slack empty file = %+v, %v", r, err)
	}
}

func TestSaveReceivedAttachments(t *testing.T) {
	_, owner, other := enabled(t)
	prev := hostOf
	host := owner
	hostOf = func() (string, int, bool) { return host.Provider, host.HostPID, true }
	t.Cleanup(func() { hostOf = prev })
	mid := "s" + strings.Repeat("b", 40)
	received, err := attach.SaveDownloads("2026-12-04", mid, []attach.Download{{ID: "F1", Name: "notes.txt", Size: 4}}, func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("data")), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r := store.Receipt{ID: mid, From: store.Party{Remote: true}, To: LocalParty(owner), Status: store.Delivered, Attachments: received}
	for _, tc := range []struct {
		name   string
		mutate func(*store.Receipt)
	}{
		{"other recipient", func(r *store.Receipt) { r.To = LocalParty(other) }},
		{"not delivered", func(r *store.Receipt) { r.Status = store.Pending }},
		{"outbound", func(r *store.Receipt) { r.From = LocalParty(other) }},
		{"remote recipient", func(r *store.Receipt) { r.To.Remote = true }},
		{"text only", func(r *store.Receipt) { r.Attachments = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejected := r
			tc.mutate(&rejected)
			if err := store.CreateReceipt(rejected); err != nil {
				t.Fatal(err)
			}
			if _, err := SaveAttachments(owner.Session, mid); err == nil {
				t.Fatal("saved from an ineligible receipt")
			}
		})
	}
	if err := store.CreateReceipt(r); err != nil {
		t.Fatal(err)
	}
	host = other
	if _, err := SaveAttachments(owner.Session, mid); err == nil {
		t.Fatal("other host impersonated the recipient")
	}
	host = owner
	if _, err := os.Stat(filepath.Join(owner.Cwd, ".crossping-inbox")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected workspace write before save:", err)
	}
	// The receiver has since switched to another working directory.
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Upsert(store.Registration{ID: owner.Session, Provider: owner.Provider, HostPID: owner.HostPID, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	files, err := SaveAttachments(owner.Session, mid)
	if err != nil || len(files) != 1 || files[0] != filepath.Join(cwd, ".crossping-inbox", mid, "F1", "notes.txt") {
		t.Fatalf("workspace copies: %q, %v", files, err)
	}
	if data, err := os.ReadFile(files[0]); err != nil || string(data) != "data" {
		t.Fatalf("workspace content: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(owner.Cwd, ".crossping-inbox")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("used the previous working directory:", err)
	}
}
